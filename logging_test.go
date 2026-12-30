package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
)

func captureLog(t *testing.T, service, level string) *bytes.Buffer {
	t.Helper()
	prev:=slog.Default()
	t.Cleanup(func(){slog.SetDefault(prev)})
	var out bytes.Buffer
	if e:=configureLogging(service,level,&out);e!=nil{t.Fatal(e)}
	return &out
}

func TestLogErrorRedaction(t *testing.T) {
	for _,test:=range []struct{err error;hidden,visible string}{
		{&url.Error{Op:"Get",URL:"https://admin:topsecret@example.invalid/dog-name?token=private",Err:errors.New("network unavailable")},"topsecret","network unavailable"},
		{errors.New("request failed https://example.invalid/private-dog?value=hidden"),"private-dog","request failed"},
		{errors.New("relay Authorization: Bearer private-token"),"private-token","redacted-header"},
		{errors.New("postgres password='secret with spaces'"),"secret with spaces","redacted"},
		{&pq.Error{Code:"23505",Message:"duplicate private-registration",Detail:"private-registration"},"private-registration","unique_violation"},
		{fmt.Errorf("browser search failed: %w",&cdpCommandError{method:"Runtime.callFunctionOn",message:"failed for confidential dog"}),"confidential dog","command rejected"},
	} {
		got:=safeLogError(test.err)
		if strings.Contains(got,test.hidden)||!strings.Contains(got,test.visible){t.Fatalf("unsafe or incomplete diagnostic: %s",got)}
	}
}

func TestLogLevelAndJobContext(t *testing.T) {
	out:=captureLog(t,"app","INFO")
	ctx:=jobLogContext(context.Background(),Job{ID:99,DogID:7,RootID:1,Direction:"up",Attempts:2})
	logger(ctx).Debug("hidden debug message")
	logger(ctx).Info("indexing")
	logger(ctx).Warn("source unavailable")
	logs:=out.String()
	for _,wanted:=range []string{"service=app","job_id=99","dog_id=7","root_id=1","direction=up","attempt=2","level=WARN","source unavailable"}{
		if !strings.Contains(logs,wanted){t.Errorf("missing %q in %s",wanted,logs)}
	}
	if strings.Contains(logs,"hidden debug message"){t.Fatal("DEBUG message visible at INFO")}
	if e:=configureLogging("app","invalid",out);e==nil{t.Fatal("invalid log level accepted")}
}

func TestHTTPLogsDoNotExposeQueriesOrHeaders(t *testing.T) {
	out:=captureLog(t,"app","DEBUG")
	mux:=http.NewServeMux()
	mux.HandleFunc("GET /api/dogs/{id}",func(w http.ResponseWriter,r *http.Request){http.Error(w,"not found",404)})
	mux.HandleFunc("GET /healthz",func(w http.ResponseWriter,r *http.Request){w.Write([]byte("ok"))})
	handler:=requestLogging(mux)
	req:=httptest.NewRequest("GET","/api/dogs/private-dog?name=hidden-registration",nil)
	req.SetBasicAuth("private-user","private-password")
	handler.ServeHTTP(httptest.NewRecorder(),req)
	handler.ServeHTTP(httptest.NewRecorder(),httptest.NewRequest("GET","/healthz",nil))
	logs:=out.String()
	for _,unwanted:=range []string{"private-dog","hidden-registration","private-user","private-password","/healthz"}{
		if strings.Contains(logs,unwanted){t.Errorf("log leaked %q: %s",unwanted,logs)}
	}
	if !strings.Contains(logs,"/api/dogs/{id}") || !strings.Contains(logs,"status=404"){t.Fatalf("missing route or status: %s",logs)}
}

func TestRegistryRequestFailureLogging(t *testing.T) {
	out:=captureLog(t,"app","DEBUG")
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		w.Header().Set("Retry-After","60")
		w.WriteHeader(429)
	}))
	defer server.Close()
	s:=PublicRegistry{Info:RegistryInfo{ID:"test-source"},Origin:server.URL,Client:server.Client(),Gate:&sourceGate{ID:8,Pacing:sourcePacing{time.Millisecond,time.Millisecond}}}
	ctx:=jobLogContext(context.Background(),Job{ID:12})
	_,e:=s.request(ctx,"/dog/private-name",url.Values{"registration":{"private-registration"}},false)
	if e==nil{t.Fatal("expected registry HTTP error")}
	logs:=out.String()
	for _,wanted:=range []string{"job_id=12","source=test-source","status=429","source backoff scheduled","registry HTTP request failed"}{
		if !strings.Contains(logs,wanted){t.Errorf("missing %q: %s",wanted,logs)}
	}
	for _,unwanted:=range []string{"private-name","private-registration"}{if strings.Contains(logs,unwanted){t.Errorf("log leaked %q",unwanted)}}
}

func TestRegistryBrowserLogsLaunchFailure(t *testing.T) {
	out:=captureLog(t,"registry-browser","INFO")
	t.Setenv("PATH",t.TempDir()) // No Chromium binary; no browser is launched.
	left,right:=net.Pipe()
	defer right.Close()
	serveBrowserConnection(context.Background(),left)
	logs:=out.String()
	for _,wanted:=range []string{"service=registry-browser","browser_session=","browser session accepted","Chromium process launch failed","Chromium executable unavailable","browser session closed"}{
		if !strings.Contains(logs,wanted){t.Errorf("missing %q: %s",wanted,logs)}
	}
}
