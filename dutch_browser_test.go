package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/temoto/robotstxt"
)

type testWriteCloser struct{ bytes.Buffer }

func (*testWriteCloser) Close() error { return nil }

func TestBrowserSearchQueryPassedAsStructuredArgument(t *testing.T) {
	writer := &testWriteCloser{}
	b := &dutchBrowser{in: writer, session: "test", messages: make(chan cdpMessage, 2), readErr: make(chan error, 1)}
	b.messages <- cdpMessage{ID: 1, Result: json.RawMessage(`{"result":{"objectId":"document-id"}}`)}
	b.messages <- cdpMessage{ID: 2, Result: json.RawMessage(`{"result":{"value":true}}`)}
	query := "Boxer \"quoted\" ' slash \\ ;"
	const fn = "function(query){return !!query}"
	var ok bool
	if err := b.callFunction(context.Background(), fn, []any{query}, &ok); err != nil || !ok {
		t.Fatalf("callFunction: %v", err)
	}
	commands := bytes.Split(bytes.TrimSuffix(writer.Bytes(), []byte{0}), []byte{0})
	if len(commands) != 2 {
		t.Fatalf("expected 2 CDP commands: %s", writer.String())
	}
	var command struct {
		Method string `json:"method"`
		Params struct {
			Function  string `json:"functionDeclaration"`
			Arguments []struct {
				Value string `json:"value"`
			} `json:"arguments"`
		} `json:"params"`
	}
	if err := json.Unmarshal(commands[1], &command); err != nil {
		t.Fatal(err)
	}
	if command.Method != "Runtime.callFunctionOn" || command.Params.Function != fn || len(command.Params.Arguments) != 1 || command.Params.Arguments[0].Value != query {
		t.Fatalf("query was not bound as a separate value: %s", commands[1])
	}
}

func TestIsolatedBrowserRelay(t *testing.T) {
	var posts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("credential forwarded")
		}
		if r.UserAgent() != registryUA {
			t.Error("wrong registry agent")
		}
		switch r.URL.Path {
		case "/start":
			http.SetCookie(w, &http.Cookie{Name: "registry_session", Value: "fixture", Path: "/"})
			fmt.Fprint(w, "<h1>search</h1>")
		case "/search":
			posts++
			c, e := r.Cookie("registry_session")
			if e != nil || c.Value != "fixture" {
				t.Error("browser cookie jar missing")
			}
			if e = r.ParseForm(); e != nil || r.Form.Get("query") != "Boxer quoted" {
				t.Errorf("search form %v %v", r.Form, e)
			}
			if r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
				t.Error("search header missing")
			}
			fmt.Fprint(w, "fixture result")
		case "/redirect":
			http.Redirect(w, r, "https://outside.example/", http.StatusFound)
		case "/limit":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(429)
		default:
			t.Errorf("unexpected upstream path: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	robots, e := robotstxt.FromString("User-agent: *\nDisallow: /private\n")
	if e != nil {
		t.Fatal(e)
	}
	registry := &PublicRegistry{Origin: server.URL, robots: robots}
	client := newConnector("", "").Client
	client.Jar, _ = cookiejar.New(nil)
	writer := &testWriteCloser{}
	b := &dutchBrowser{registry: registry, client: client, in: writer, session: "test", relay: true}
	ctx := context.Background()
	if e = b.fulfill(ctx, "1", server.URL+"/start", "GET", map[string]string{"Authorization": "Bearer secret"}, "", false); e != nil {
		t.Fatal(e)
	}
	writer.Reset()
	if e = b.fulfill(ctx, "2", server.URL+"/search", "POST", map[string]string{"Content-Type": "application/x-www-form-urlencoded", "X-Requested-With": "XMLHttpRequest", "Proxy-Authorization": "secret"}, "query=Boxer+quoted", true); e != nil {
		t.Fatal(e)
	}
	var message struct {
		Method string `json:"method"`
		Params struct {
			RequestID    string `json:"requestId"`
			ResponseCode int    `json:"responseCode"`
			Body         string `json:"body"`
		} `json:"params"`
	}
	if e = json.Unmarshal(bytes.TrimSuffix(writer.Bytes(), []byte{0}), &message); e != nil {
		t.Fatal(e)
	}
	data, e := base64.StdEncoding.DecodeString(message.Params.Body)
	if e != nil || string(data) != "fixture result" || message.Method != "Fetch.fulfillRequest" || message.Params.ResponseCode != 200 || posts != 1 {
		t.Fatalf("bad fulfilled response: %+v %q %v", message, data, e)
	}
	if e = b.fulfill(ctx, "3", "https://outside.example/search", "GET", nil, "", false); e == nil {
		t.Fatal("cross-origin destination accepted")
	}
	if e = b.fulfill(ctx, "4", server.URL+"/private", "GET", nil, "", false); e == nil {
		t.Fatal("robots denial ignored")
	}
	if e = b.fulfill(ctx, "5", server.URL+"/search", "POST", nil, "", true); e == nil {
		t.Fatal("missing post body accepted")
	}
	if e = b.fulfill(ctx, "6", server.URL+"/search", "POST", nil, strings.Repeat("x", 65537), true); e == nil {
		t.Fatal("oversized post accepted")
	}
	writer.Reset()
	if e = b.fulfill(ctx, "7", server.URL+"/redirect", "GET", nil, "", false); e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(bytes.TrimSuffix(writer.Bytes(), []byte{0}), &message); e != nil || message.Params.ResponseCode != 302 {
		t.Fatal("redirect followed instead of relayed")
	}
	var rate *browserHTTPError
	if e = b.fulfill(ctx, "8", server.URL+"/limit", "GET", nil, "", false); !errors.As(e, &rate) || rate.status != 429 || rate.retry != "120" {
		t.Fatalf("rate limit not retained: %v", e)
	}
}
