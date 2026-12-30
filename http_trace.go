package main

// TRACE is opt-in diagnostics for outbound HTTP, not a network dump. All
// production Go HTTP requests pass through traceHTTPDo, including the
// isolated Chromium relay. Do not send extra requests or read success bodies.
import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

const traceErrorBodyLimit = 2048

var traceRequestSequence atomic.Uint64
var traceSecretValue = regexp.MustCompile(`(?i)\b(?:password|passwd|token|secret|api[_-]?key|session[_-]?id|csrf[_-]?token)["']?\s*[:=]\s*(?:"[^"]*(?:"|$)|'[^']*(?:'|$)|[^\s,;]+)`)

// Profile paths can contain names and arbitrary configured API paths can
// contain credentials. Preserve recognised public endpoint segments only.
func traceEndpoint(u *url.URL) (origin,path string, query bool) {
	if u==nil{return "","",false}
	origin=u.Scheme+"://"+u.Host
	parts:=strings.Split(u.Path,"/")
	for i,p:=range parts {
		switch strings.ToLower(p) {
		case "", "robots.txt","search","search.php","home","details","hund.php","boxer","breeds","directory",
			"pedigree","offspring","descendance","chien","chiens","lofselect","recherche-chien","repertoire-etalons",
			"affiche_etalons.php","affiche_portee.php","api","avlsdatabase","default.asp","chiots":
		default:parts[i]="[redacted]"
		}
	}
	return origin,strings.Join(parts,"/"),u.RawQuery!=""
}

func traceMediaType(value string) string {
	media,_,e:=mime.ParseMediaType(value)
	if e!=nil{return ""}
	return media
}
func traceTextType(media string) bool {
	return media=="text/plain" || media=="text/html" || media=="application/xhtml+xml" ||
		media=="application/json" || strings.HasSuffix(media,"+json")
}

// Replaying the bytes (and any original read error) is essential for Chromium
// responses that still need to be delivered to the browser on HTTP 4xx.
type traceReplayBody struct {
	io.Reader
	io.Closer
}
type traceReadError struct {err error}
func (r *traceReadError) Read([]byte)(int,error) {
	if r.err==nil{return 0,io.EOF}
	err:=r.err;r.err=nil
	return 0,err
}

// Capture only explicitly known request values for redaction, never log the
// request form or cookie/authorization headers. GetBody is an independent
// copy; it does not consume the actual outgoing request stream.
func traceSensitiveValues(req *http.Request, client *http.Client) []string {
	var values []string
	add:=func(v string){if v!=""{values=append(values,v)}}
	if req.URL!=nil {
		for _,vs:=range req.URL.Query(){for _,v:=range vs{add(v)}}
		if req.URL.User!=nil {add(req.URL.User.Username());password,_:=req.URL.User.Password();add(password)}
		// Redact non-public path segments echoed by server errors.
		_,safePath,_:=traceEndpoint(req.URL)
		original,safe:=strings.Split(req.URL.Path,"/"),strings.Split(safePath,"/")
		for i,part:=range safe {if part=="[redacted]" && i<len(original){add(original[i])}}
		if client.Jar!=nil {for _,c:=range client.Jar.Cookies(req.URL){add(c.Value)}}
	}
	for name,vs:=range req.Header {
		switch strings.ToLower(name) {
		case "authorization","proxy-authorization","cookie","requestverificationtoken","x-csrf-token","x-xsrf-token","x-api-key":
			for _,v:=range vs {add(v);if p:=strings.Fields(v);len(p)==2{add(p[1])}}
		}
	}
	for _,c:=range req.Cookies(){add(c.Value)}
	if req.GetBody!=nil && traceMediaType(req.Header.Get("Content-Type"))=="application/x-www-form-urlencoded" {
		if copyBody,e:=req.GetBody();e==nil{
			data,e:=io.ReadAll(io.LimitReader(copyBody,64<<10));copyBody.Close()
			if e==nil {if form,e:=url.ParseQuery(string(data));e==nil {for _,vs:=range form{for _,v:=range vs{add(v)}}}}
		}
	}
	return values
}

// Error JSON is restricted to diagnostic fields; arbitrary keys (including
// token, dog and owner fields) and their values are removed. A truncated
// JSON document cannot be safely decoded, so it is not dumped as raw text.
func traceJSONDiagnostic(value any) any {
	switch v:=value.(type){
	case map[string]any:
		out:=map[string]any{}
		for k,child:=range v {
			switch strings.ToLower(k){
			case "error","errors","message","detail","title","reason","code","status":
				out[k]=traceJSONDiagnostic(child)
			}
		}
		return out
	case []any:
		out:=make([]any,0,len(v))
		for _,child:=range v {out=append(out,traceJSONDiagnostic(child))}
		return out
	case string,float64,bool,nil:return v
	default:return nil
	}
}

func traceHTMLText(data []byte) string {
	doc,e:=html.Parse(bytes.NewReader(data))
	if e!=nil{return "[unreadable HTML error body]"}
	var buf strings.Builder
	var walk func(*html.Node)
	walk=func(n *html.Node) {
		if n.Type==html.ElementNode {
			switch n.Data {case "script","style","form","textarea","input","template","noscript":return}
		}
		if n.Type==html.TextNode {buf.WriteString(n.Data);buf.WriteByte(' ')}
		for child:=n.FirstChild;child!=nil;child=child.NextSibling{walk(child)}
	}
	walk(doc)
	return buf.String()
}
// Match all overlaps, including URL/form and JSON encodings. The mask is
// sized from the bounded diagnostic text, not the number of credentials.
// Only constant markers and bytes from the diagnostic text enter the result.
func traceRedactValues(msg string, sensitive []string) string {
	if msg=="" || len(sensitive)==0{return msg}
	mask:=make([]bool,len(msg))
	mark:=func(value string) {
		if value=="" || len(value)>len(msg){return}
		for offset:=0;offset<=len(msg)-len(value); {
			index:=strings.Index(msg[offset:],value)
			if index<0{break}
			start:=offset+index
			for i:=start;i<start+len(value);i++{mask[i]=true}
			offset=start+1
		}
	}
	for _,value:=range sensitive {
		if value==""{continue}
		mark(value)
		mark(url.QueryEscape(value))
		mark(url.PathEscape(value))
		if encoded,e:=json.Marshal(value);e==nil && len(encoded)>=2 {
			mark(string(encoded[1:len(encoded)-1]))
		}
	}
	var out strings.Builder
	for i:=0;i<len(msg); {
		if !mask[i]{out.WriteByte(msg[i]);i++;continue}
		out.WriteString("[redacted]")
		for i<len(msg) && mask[i]{i++}
	}
	return out.String()
}

func traceErrorPreview(sample []byte, media string, sensitive []string) string {
	if len(sample)==0{return ""}
	var msg string
	switch {
	case media=="application/json"||strings.HasSuffix(media,"+json"):
		var value any
		if json.Unmarshal(sample,&value)!=nil{return "[incomplete or invalid JSON error body omitted]"}
		b,e:=json.Marshal(traceJSONDiagnostic(value));if e!=nil{return "[unreadable JSON error body]"}
		msg=string(b)
	case media=="text/html"||media=="application/xhtml+xml":msg=traceHTMLText(sample)
	case media=="text/plain":msg=string(sample)
	default:return "[non-text error body omitted]"
	}
	// Mark matching spans in the response text, then copy only unmarked
	// response bytes. Credential strings themselves are never copied into
	// an output buffer or passed to a string replacer that generates logs.
	msg=traceRedactValues(msg,sensitive)
	msg=strings.Join(strings.Fields(msg)," ")
	msg=logHeader.ReplaceAllString(msg,"[redacted-header]")
	msg=logBearer.ReplaceAllString(msg,"[redacted-credential]")
	msg=logURL.ReplaceAllString(msg,"[redacted-url]")
	msg=traceSecretValue.ReplaceAllString(msg,"[redacted-secret]")
	msg=logSecret.ReplaceAllString(msg,"[redacted-secret]")
	msg=strings.ToValidUTF8(strings.Join(strings.Fields(msg)," "),"�")
	if len(msg)>traceErrorBodyLimit {
		msg=msg[:traceErrorBodyLimit]
		for !utf8.ValidString(msg){msg=msg[:len(msg)-1]}
	}
	return msg
}

func traceHTTPDo(ctx context.Context, client *http.Client, req *http.Request, source, transport string) (*http.Response,error) {
	l:=logger(ctx)
	if !l.Enabled(ctx,levelTrace){return client.Do(req)}
	id:=traceRequestSequence.Add(1)
	origin,path,query:=traceEndpoint(req.URL)
	l=l.With("request_id",id,"source",source,"transport",transport,"method",req.Method,"origin",origin,"path",path,"query_present",query)
	sensitive:=traceSensitiveValues(req,client)
	l.Log(ctx,levelTrace,"outbound HTTP request","content_type",traceMediaType(req.Header.Get("Content-Type")),"content_length",req.ContentLength)
	start:=time.Now()
	resp,e:=client.Do(req)
	if e!=nil{
		l.Log(ctx,levelTrace,"outbound HTTP request failed","duration",time.Since(start),"error",safeLogError(e))
		return resp,e
	}
	media:=traceMediaType(resp.Header.Get("Content-Type"))
	l.Log(ctx,levelTrace,"outbound HTTP response","status",resp.StatusCode,"content_type",media,"content_length",resp.ContentLength,"duration",time.Since(start),"retry_after",retryAfter(resp.Header.Get("Retry-After"),time.Now()))
	if resp.StatusCode<400 || resp.Body==nil{return resp,nil}
	if encoding:=resp.Header.Get("Content-Encoding"); encoding!="" && !strings.EqualFold(encoding,"identity") {
		l.Log(ctx,levelTrace,"outbound HTTP error body","body_omitted","encoded response")
		return resp,nil
	}
	if !traceTextType(media) {
		l.Log(ctx,levelTrace,"outbound HTTP error body","body_omitted","unsupported or missing content type")
		return resp,nil
	}
	// Read one extra byte only to flag truncation, then replay every byte
	// consumed, preserving Close and any read error for downstream readers.
	body:=resp.Body
	sample,readErr:=io.ReadAll(io.LimitReader(body,traceErrorBodyLimit+1))
	readers:=[]io.Reader{bytes.NewReader(sample)}
	if readErr!=nil {readers=append(readers,&traceReadError{err:readErr})}
	readers=append(readers,body)
	resp.Body=&traceReplayBody{Reader:io.MultiReader(readers...),Closer:body}
	truncated:=len(sample)>traceErrorBodyLimit
	if truncated{sample=sample[:traceErrorBodyLimit]}
	sampleBytes:=len(sample)
	for _,c:=range resp.Cookies(){sensitive=append(sensitive,c.Value)}
	if truncated {
		// Avoid printing a partial request-derived credential at the boundary.
		// Leave the replay buffer untouched; only alter the preview copy.
		end:=string(sample)
		longest:=0
		for _,v:=range sensitive{
			for _,variant:=range []string{v,url.QueryEscape(v),url.PathEscape(v)}{
				for n:=min(len(variant)-1,len(end));n>=4 && n>longest;n--{
					if strings.HasSuffix(end,variant[:n]){longest=n;break}
				}
			}
		}
		if longest>0{sample=[]byte(end[:len(end)-longest]+"[redacted]")}
	}
	preview:=traceErrorPreview(sample,media,sensitive)
	l.Log(ctx,levelTrace,"outbound HTTP error body","status",resp.StatusCode,"body_preview",preview,"sample_bytes",sampleBytes,"truncated",truncated || len(preview)>=traceErrorBodyLimit,"read_error",safeLogError(readErr))
	return resp,nil
}

// With local native Chromium (rather than the isolated relay) CDP reports
// request/response metadata. Fetching response bodies through CDP would
// allocate the entire body, violating our bounded logging guarantee.
func traceNativeBrowser(ctx context.Context, source, event, raw, method, resourceType, networkID string, status int) {
	l:=logger(ctx)
	if !l.Enabled(ctx,levelTrace){return}
	u,e:=url.Parse(raw)
	if e!=nil{return}
	origin,path,query:=traceEndpoint(u)
	l.Log(ctx,levelTrace,fmt.Sprintf("native Chromium HTTP %s",event),"source",source,"transport","native-chromium","method",method,"origin",origin,"path",path,"query_present",query,"resource_type",resourceType,"browser_request_id",networkID,"status",status)
}
