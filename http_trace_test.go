package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTraceLogLevel(t *testing.T) {
	out:=captureLog(t,"app","TRACE")
	ctx:=context.Background()
	logger(ctx).Log(ctx,levelTrace,"trace event")
	logger(ctx).Debug("debug event")
	if logs:=out.String();!strings.Contains(logs,"level=TRACE")||!strings.Contains(logs,"debug event"){t.Fatalf("missing TRACE/DEBUG: %s",logs)}
}

func TestTraceSuccessfulResponseNoBody(t *testing.T) {
	out:=captureLog(t,"app","TRACE")
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		w.Header().Set("Content-Type","text/plain")
		_,_=io.WriteString(w,"SUCCESS BODY MUST NOT BE LOGGED")
	}))
	defer server.Close()
	ctx:=jobLogContext(context.Background(),Job{ID:52})
	req,e:=http.NewRequestWithContext(ctx,"POST",server.URL+"/search/private-slug?name=private-dog",strings.NewReader("private-form-body"))
	if e!=nil{t.Fatal(e)}
	req.Header.Set("Authorization","Bearer private-token")
	resp,e:=traceHTTPDo(ctx,server.Client(),req,"fixture","chromium-relay")
	if e!=nil{t.Fatal(e)}
	data,e:=io.ReadAll(resp.Body);resp.Body.Close()
	if e!=nil||string(data)!="SUCCESS BODY MUST NOT BE LOGGED"{t.Fatalf("body changed: %q %v",data,e)}
	logs:=out.String()
	for _,wanted:=range []string{"outbound HTTP request","outbound HTTP response","job_id=52","transport=chromium-relay","status=200","request_id=","query_present=true","/search/[redacted]"}{
		if !strings.Contains(logs,wanted){t.Errorf("missing %q: %s",wanted,logs)}
	}
	for _,unwanted:=range []string{"SUCCESS BODY MUST NOT BE LOGGED","private-slug","private-dog","private-form-body","private-token","body_preview"}{
		if strings.Contains(logs,unwanted){t.Errorf("log leaked %q: %s",unwanted,logs)}
	}
}

func TestTraceErrorBodyBoundedAndReplayed(t *testing.T) {
	out:=captureLog(t,"app","TRACE")
	body:="Rate limit exceeded; private-dog private-token private-form-value private-cookie "+strings.Repeat("x",traceErrorBodyLimit+100)+"TAIL_NOT_LOGGED"
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		w.Header().Set("Content-Type","text/plain")
		w.Header().Set("Retry-After","60")
		w.WriteHeader(429)
		_,_=io.WriteString(w,body)
	}))
	defer server.Close()
	ctx:=context.Background()
	req,e:=http.NewRequestWithContext(ctx,"POST",server.URL+"/search?name=private-dog",strings.NewReader("q=private-form-value"))
	if e!=nil{t.Fatal(e)}
	req.Header.Set("Content-Type","application/x-www-form-urlencoded")
	req.Header.Set("Authorization","Bearer private-token")
	req.AddCookie(&http.Cookie{Name:"session",Value:"private-cookie"})
	resp,e:=traceHTTPDo(ctx,server.Client(),req,"fixture","http")
	if e!=nil{t.Fatal(e)}
	data,e:=io.ReadAll(resp.Body);resp.Body.Close()
	if e!=nil||string(data)!=body{t.Fatalf("error body changed: bytes=%d error=%v",len(data),e)}
	logs:=out.String()
	for _,wanted:=range []string{"status=429","Rate limit exceeded","truncated=true","sample_bytes=2048","retry_after=1m0s"}{
		if !strings.Contains(logs,wanted){t.Errorf("missing %q: %s",wanted,logs)}
	}
	for _,unwanted:=range []string{"private-dog","private-token","private-form-value","private-cookie","TAIL_NOT_LOGGED"}{
		if strings.Contains(logs,unwanted){t.Errorf("log leaked %q",unwanted)}
	}
}

func TestTraceBodyFormats(t *testing.T) {
	jsonPreview:=traceErrorPreview([]byte(`{"message":"Service unavailable","token":"hidden-token","dog":{"name":"private-dog"}}`),"application/json",nil)
	if !strings.Contains(jsonPreview,"Service unavailable")||strings.Contains(jsonPreview,"hidden-token")||strings.Contains(jsonPreview,"private-dog"){t.Fatalf("JSON preview=%q",jsonPreview)}
	htmlPreview:=traceErrorPreview([]byte(`<html><title>Server error</title><script>hidden-script</script><form>hidden-form</form><h1>Try later</h1></html>`),"text/html",nil)
	if !strings.Contains(htmlPreview,"Try later")||strings.Contains(htmlPreview,"hidden-script")||strings.Contains(htmlPreview,"hidden-form"){t.Fatalf("HTML preview=%q",htmlPreview)}
	if got:=traceErrorPreview([]byte(`{"token":"partial-secret`),"application/json",nil);strings.Contains(got,"partial-secret"){t.Fatalf("truncated JSON=%q",got)}
}

type traceTestTransport func(*http.Request)(*http.Response,error)
func (f traceTestTransport) RoundTrip(req *http.Request)(*http.Response,error){return f(req)}

type traceTestBody struct{reads int; closed bool; fail bool}
func (b *traceTestBody) Read(p []byte)(int,error){
	b.reads++
	if b.fail{return copy(p,"failed body"),errors.New("fixture read failure")}
	return 0,io.EOF
}
func (b *traceTestBody) Close()error{b.closed=true;return nil}

func TestTraceNoReadOutsideErrorAndPreservesReadErrors(t *testing.T) {
	for _,test:=range []struct{level string;status int;media string;shouldRead bool}{
		{"DEBUG",500,"text/plain",false},{"TRACE",200,"text/plain",false},{"TRACE",500,"application/octet-stream",false},{"TRACE",500,"text/plain",true},
	}{
		t.Run(test.level+test.media+http.StatusText(test.status),func(t *testing.T){
			_ = captureLog(t,"app",test.level)
			body:=&traceTestBody{fail:true}
			client:=&http.Client{Transport:traceTestTransport(func(req *http.Request)(*http.Response,error){return &http.Response{StatusCode:test.status,Header:http.Header{"Content-Type":{test.media}},Body:body,Request:req},nil})}
			req,_:=http.NewRequest("GET","https://example.invalid/search",nil)
			resp,e:=traceHTTPDo(context.Background(),client,req,"fixture","http")
			if e!=nil{t.Fatal(e)}
			if (body.reads>0)!=test.shouldRead{t.Fatalf("unexpected reads=%d",body.reads)}
			data,e:=io.ReadAll(resp.Body)
			if string(data)!="failed body"||e==nil||e.Error()!="fixture read failure"{t.Fatalf("read error lost: %q %v",data,e)}
			resp.Body.Close()
			if !body.closed{t.Fatal("close not forwarded")}
		})
	}
}


// Credential patterns may overlap or occur in escaped server error messages.
// A redaction marker must not be reprocessed by subsequent short patterns.
func TestTraceRedactValues(t *testing.T) {
	for _,test:=range []struct{
		message string
		values []string
		want string
	}{
		{"prefix abcdef suffix",[]string{"abc","cdef"},"prefix [redacted] suffix"},
		{"aaaa",[]string{"aaa"},"[redacted]"},
		{"ok secret%2Fvalue secret%20value secret+value",[]string{"secret/value","secret value"},"ok [redacted] [redacted] [redacted]"},
		{`error \"secret\"`,[]string{`"secret"`},"error [redacted]"},
		{"redacted token",[]string{"token","redacted"},"[redacted] [redacted]"},
		{"no secrets",[]string{"","too-long-to-match"},"no secrets"},
	}{
		if got:=traceRedactValues(test.message,test.values);got!=test.want{t.Errorf("traceRedactValues(%q)=%q, want %q",test.message,got,test.want)}
	}
}
