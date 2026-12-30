package main

// Chromium is used only for the public Dutch Dog Data search form, because
// its result table is populated by JavaScript. CDP uses anonymous local pipes
// on the host or a dedicated internal Swarm service, with fixed-origin HTTP relay.
import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/net/html"
)

type browserHTTPError struct {
	status int
	retry  string
}

func (e *browserHTTPError) Error() string {
	return fmt.Sprintf("Dutch Dog Data browser HTTP %d; cooling down", e.status)
}

type cdpMessage struct {
	ID      int             `json:"id"`
	Method  string          `json:"method"`
	Session string          `json:"sessionId"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error"`
}
type dutchBrowser struct {
	registry   *PublicRegistry
	process    *chromiumProcess
	cancel     context.CancelFunc
	conn       net.Conn
	in         io.WriteCloser
	out        io.ReadCloser
	client     *http.Client
	relay      bool
	messages   chan cdpMessage
	readErr    chan error
	session    string
	seq        int
	navigation int
	blocked    error
}

func newDutchBrowser(ctx context.Context, s *PublicRegistry) (*dutchBrowser, error) {
	c, cancel := context.WithCancel(ctx)
	b := &dutchBrowser{registry: s, cancel: cancel, messages: make(chan cdpMessage, 32), readErr: make(chan error, 1)}
	var e error
	if addr := strings.TrimSpace(os.Getenv("DUTCH_BROWSER_ADDR")); addr != "" {
		// DNS/service convergence can briefly lag Swarm task startup.
		dialCtx, done := context.WithTimeout(c, 8*time.Second)
		for {
			b.conn, e = (&net.Dialer{Timeout: 2 * time.Second}).DialContext(dialCtx, "tcp", addr)
			if e == nil || dialCtx.Err() != nil {
				break
			}
			select {
			case <-dialCtx.Done():
			case <-time.After(250 * time.Millisecond):
			}
		}
		done()
		if e != nil {
			b.close()
			return nil, fmt.Errorf("connect isolated registry browser: %w", e)
		}
		b.in, b.out = b.conn, b.conn
		b.relay = true
		// Separate cookie jar and redirect policy for this transient browser only.
		client := *s.Client
		client.Jar, _ = cookiejar.New(nil)
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		b.client = &client
	} else {
		b.process, e = startChromium(c, false)
		if e != nil {
			b.close()
			return nil, e
		}
		b.in, b.out = b.process.in, b.process.out
	}
	go b.read(c)
	var target struct {
		TargetID string `json:"targetId"`
	}
	start, done := context.WithTimeout(ctx, 25*time.Second)
	defer done()
	if e = b.call(start, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &target); e != nil {
		if b.process != nil {
			e = b.process.startupError(e)
		}
		b.close()
		return nil, fmt.Errorf("Chromium startup failed: %w", e)
	}
	var attach struct {
		SessionID string `json:"sessionId"`
	}
	if e = b.call(start, "", "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &attach); e != nil {
		b.close()
		return nil, e
	}
	b.session = attach.SessionID
	for _, method := range []string{"Page.enable", "Network.enable", "Runtime.enable", "Fetch.enable"} {
		params := map[string]any{}
		if method == "Network.enable" {
			params["maxPostDataSize"] = 65536
		}
		if method == "Fetch.enable" {
			params["patterns"] = []map[string]string{{"urlPattern": "*", "requestStage": "Request"}}
		}
		if e = b.call(start, b.session, method, params, nil); e != nil {
			b.close()
			return nil, e
		}
	}
	return b, nil
}
func (b *dutchBrowser) close() {
	if b.cancel != nil {
		b.cancel()
	}
	if b.conn != nil {
		b.conn.Close()
	}
	if b.process != nil {
		b.process.close()
	}
}
func (b *dutchBrowser) read(ctx context.Context) {
	reader := bufio.NewReader(b.out)
	for {
		// CDP pipe messages are NUL-delimited JSON. Bound memory even on malformed
		// or unexpectedly large responses (rendered search pages are much smaller).
		var data []byte
		for {
			chunk, err := reader.ReadSlice(0)
			if len(data)+len(chunk) > 4<<20 {
				b.readErr <- errors.New("Chromium message exceeds limit")
				return
			}
			data = append(data, chunk...)
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err != nil {
				b.readErr <- errors.New("Chromium debugging pipe closed")
				return
			}
			break
		}
		var msg cdpMessage
		if e := json.Unmarshal(data[:len(data)-1], &msg); e != nil {
			b.readErr <- errors.New("invalid Chromium message")
			return
		}
		select {
		case b.messages <- msg:
		case <-ctx.Done():
			return
		}
	}
}
func (b *dutchBrowser) send(session, method string, params any) (int, error) {
	b.seq++
	id := b.seq
	msg := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		msg["sessionId"] = session
	}
	data, e := json.Marshal(msg)
	if e != nil {
		return id, e
	}
	_, e = b.in.Write(append(data, 0))
	return id, e
}
func (b *dutchBrowser) call(ctx context.Context, session, method string, params any, result any) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if b.conn != nil {
		if deadline, ok := ctx.Deadline(); ok {
			_ = b.conn.SetWriteDeadline(deadline)
		}
	}
	id, e := b.send(session, method, params)
	if e != nil {
		return errors.New("Chromium command pipe closed")
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e := <-b.readErr:
			return e
		case msg := <-b.messages:
			if msg.ID == id {
				if msg.Error != nil {
					return fmt.Errorf("Chromium %s: %s", method, msg.Error.Message)
				}
				if b.blocked != nil {
					return b.blocked
				}
				if result != nil {
					return json.Unmarshal(msg.Result, result)
				}
				return nil
			}
			if msg.ID != 0 && msg.Error != nil {
				return fmt.Errorf("Chromium asynchronous command failed: %s", msg.Error.Message)
			}
			if msg.Method != "" && msg.Session == b.session {
				if e = b.event(ctx, msg); e != nil {
					return e
				}
				if b.blocked != nil {
					return b.blocked
				}
			}
		}
	}
}

// A paused request must be from the fixed registry HTTPS origin and allowed
// by robots.txt. Block other origins, images/fonts/media, and downloads;
// HTML, JS, CSS and same-origin search requests may render normally.
func (b *dutchBrowser) allowed(raw, kind string) bool {
	u, e := url.Parse(raw)
	origin, e2 := url.Parse(b.registry.Origin)
	if e != nil || e2 != nil || u.User != nil || u.Scheme != origin.Scheme || u.Host != origin.Host {
		return false
	}
	switch kind {
	case "Image", "Font", "Media", "Ping", "WebSocket", "EventSource":
		return false
	}
	return b.registry.robotsAllows(u.RequestURI())
}
func (b *dutchBrowser) event(ctx context.Context, msg cdpMessage) error {
	switch msg.Method {
	case "Fetch.requestPaused":
		var p struct {
			RequestID    string `json:"requestId"`
			ResourceType string `json:"resourceType"`
			Request      struct {
				URL             string            `json:"url"`
				Method          string            `json:"method"`
				Headers         map[string]string `json:"headers"`
				PostData        string            `json:"postData"`
				HasPostData     bool              `json:"hasPostData"`
				PostDataEntries []struct {
					Bytes string `json:"bytes"`
				} `json:"postDataEntries"`
			} `json:"request"`
		}
		if e := json.Unmarshal(msg.Params, &p); e != nil {
			return e
		}
		if b.allowed(p.Request.URL, p.ResourceType) && (p.Request.Method == "GET" || p.Request.Method == "POST" || p.Request.Method == "HEAD") {
			if b.relay {
				body := p.Request.PostData
				if body == "" && len(p.Request.PostDataEntries) > 0 {
					var data strings.Builder
					for _, entry := range p.Request.PostDataEntries {
						part, e := base64.StdEncoding.DecodeString(entry.Bytes)
						if e != nil || data.Len()+len(part) > 64<<10 {
							return errors.New("invalid or oversized browser request body")
						}
						data.Write(part)
					}
					body = data.String()
				}
				return b.fulfill(ctx, p.RequestID, p.Request.URL, p.Request.Method, p.Request.Headers, body, p.Request.HasPostData)
			}
			_, e := b.send(b.session, "Fetch.continueRequest", map[string]string{"requestId": p.RequestID})
			return e
		}
		_, e := b.send(b.session, "Fetch.failRequest", map[string]string{"requestId": p.RequestID, "errorReason": "BlockedByClient"})
		if p.ResourceType == "Document" || p.ResourceType == "XHR" || p.ResourceType == "Fetch" {
			b.blocked = errors.New("Dutch Dog Data search request blocked by origin or robots policy")
		}
		return e
	case "Page.frameNavigated":
		var p struct {
			Frame struct {
				ParentID string `json:"parentId"`
			} `json:"frame"`
		}
		if json.Unmarshal(msg.Params, &p) == nil && p.Frame.ParentID == "" {
			b.navigation++
		}
	case "Network.responseReceived":
		var p struct {
			Type     string `json:"type"`
			Response struct {
				Status  int            `json:"status"`
				Headers map[string]any `json:"headers"`
			} `json:"response"`
		}
		if e := json.Unmarshal(msg.Params, &p); e != nil {
			return e
		}
		if p.Response.Status == 403 || p.Response.Status == 429 || p.Response.Status == 401 || p.Response.Status >= 500 || p.Response.Status >= 400 && (p.Type == "Document" || p.Type == "XHR" || p.Type == "Fetch") {
			ra := ""
			for k, v := range p.Response.Headers {
				if strings.EqualFold(k, "retry-after") {
					ra = fmt.Sprint(v)
				}
			}
			b.blocked = &browserHTTPError{p.Response.Status, ra}
		}
	}
	return nil
}

func (b *dutchBrowser) evaluate(ctx context.Context, expr string, out any) error {
	var reply struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	if e := b.call(ctx, b.session, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, &reply); e != nil {
		return e
	}
	if len(reply.Exception) > 0 || len(reply.Result.Value) == 0 {
		return errors.New("Dutch Dog Data search interface script unavailable")
	}
	return json.Unmarshal(reply.Result.Value, out)
}

// CDP passes values as JSON arguments, never as text interpolated into JS.
func (b *dutchBrowser) callFunction(ctx context.Context, fn string, args []any, out any) error {
	var object struct {
		Result struct {
			ObjectID string `json:"objectId"`
		} `json:"result"`
	}
	if e := b.call(ctx, b.session, "Runtime.evaluate", map[string]any{"expression": "document"}, &object); e != nil {
		return e
	}
	if object.Result.ObjectID == "" {
		return errors.New("search document unavailable")
	}
	values := make([]map[string]any, 0, len(args))
	for _, arg := range args {
		values = append(values, map[string]any{"value": arg})
	}
	var reply struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	if e := b.call(ctx, b.session, "Runtime.callFunctionOn", map[string]any{"objectId": object.Result.ObjectID, "functionDeclaration": fn, "arguments": values, "returnByValue": true}, &reply); e != nil {
		return e
	}
	if len(reply.Exception) > 0 || len(reply.Result.Value) == 0 {
		return errors.New("Dutch Dog Data search form script failed")
	}
	return json.Unmarshal(reply.Result.Value, out)
}

// Fulfil browser HTTP requests in the application, not the isolated browser
// container. A single fixed origin, robots checks and the source request gate
// continue to apply. Never forward application credentials or arbitrary URLs.
func (b *dutchBrowser) fulfill(ctx context.Context, id, raw, method string, headers map[string]string, body string, hasBody bool) error {
	if method != "GET" && method != "HEAD" && method != "POST" {
		return errors.New("browser relay method denied")
	}
	if len(body) > 64<<10 || hasBody && body == "" {
		return errors.New("Dutch Dog Data browser request body missing or too large")
	}
	// Construct the destination from the configured registry origin rather
	// than treating a browser-supplied URL as a fetch destination.
	candidate, e := url.Parse(raw)
	if e != nil || !b.allowed(raw, "XHR") {
		return errors.New("browser relay destination denied")
	}
	destination, e := url.Parse(b.registry.Origin)
	if e != nil {
		return e
	}
	destination.Path, destination.RawPath, destination.RawQuery = candidate.Path, candidate.RawPath, candidate.RawQuery
	req, e := http.NewRequestWithContext(ctx, method, destination.String(), strings.NewReader(body))
	if e != nil {
		return e
	}
	for key, value := range headers {
		switch strings.ToLower(key) {
		case "accept", "accept-language", "content-type", "origin", "referer", "x-requested-with", "requestverificationtoken", "x-csrf-token", "x-xsrf-token":
			req.Header.Set(key, value)
		}
	}
	req.Header.Set("User-Agent", registryUA)
	resp, e := b.client.Do(req)
	if e != nil {
		return errors.New("Dutch Dog Data browser relay request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return &browserHTTPError{resp.StatusCode, resp.Header.Get("Retry-After")}
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if e != nil || len(data) > 4<<20 {
		return errors.New("Dutch Dog Data browser relay response too large or unreadable")
	}
	responseHeaders := []map[string]string{}
	for key, values := range resp.Header {
		switch strings.ToLower(key) {
		case "content-length", "transfer-encoding", "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "trailer", "upgrade":
			continue
		}
		for _, value := range values {
			responseHeaders = append(responseHeaders, map[string]string{"name": key, "value": value})
		}
	}
	_, e = b.send(b.session, "Fetch.fulfillRequest", map[string]any{"requestId": id, "responseCode": resp.StatusCode, "responseHeaders": responseHeaders, "body": base64.StdEncoding.EncodeToString(data)})
	return e
}

func (b *dutchBrowser) wait(ctx context.Context, check func() (bool, error)) error {
	for {
		ok, e := check()
		if e != nil {
			return e
		}
		if ok {
			return nil
		}
		t := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}
func (b *dutchBrowser) open(ctx context.Context) error {
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	if e := b.call(ctx, b.session, "Page.navigate", map[string]string{"url": b.registry.Origin + "/"}, &nav); e != nil {
		return e
	}
	if nav.ErrorText != "" {
		return errors.New("Dutch Dog Data home navigation failed")
	}
	return b.wait(ctx, func() (bool, error) {
		var ready bool
		e := b.evaluate(ctx, `document.readyState==="complete" && !!document.querySelector("#searchBox .query-form-control") && !!document.querySelector("#searchBox .btn-search")`, &ready)
		if transientCDPContext(e) {
			return false, nil
		}
		return ready, e
	})
}

func transientCDPContext(e error) bool {
	if e == nil {
		return false
	}
	return strings.Contains(e.Error(), "Cannot find context") || strings.Contains(e.Error(), "Execution context was destroyed") || strings.Contains(e.Error(), "Inspected target navigated")
}
func (b *dutchBrowser) search(ctx context.Context, query string) (*html.Node, error) {
	var ok bool
	before := b.navigation
	// The first search navigates to /Home/Search. Subsequent searches
	// redraw the table on that same page. Observe the actual tbody redraw
	// so a second search cannot accidentally consume stale previous rows.
	expr := `function(query){const input=document.querySelector("#searchBox .query-form-control"),button=document.querySelector("#searchBox .btn-search"); if(!input||!button)return false;
	if(window.__boxerIndexObserver)window.__boxerIndexObserver.disconnect();
	window.__boxerIndexDrawn=false;
	const table=document.querySelector("#tblResults");
	if(table){window.__boxerIndexObserver=new MutationObserver(records=>{if(records.some(r=>r.target.nodeType===1&&(r.target.closest("tbody")||[...r.addedNodes,...r.removedNodes].some(n=>n.nodeName==="TBODY"))))window.__boxerIndexDrawn=true;});window.__boxerIndexObserver.observe(table,{childList:true,subtree:true});}
	input.value=query;input.dispatchEvent(new Event("input",{bubbles:true}));input.dispatchEvent(new Event("change",{bubbles:true}));setTimeout(()=>button.click(),0);return true}`
	if e := b.callFunction(ctx, expr, []any{query}, &ok); e != nil {
		return nil, e
	}
	if !ok {
		return nil, errors.New("Dutch Dog Data search controls missing")
	}
	var markup string
	e := b.wait(ctx, func() (bool, error) {
		// In the first search, the root document changes; in later searches,
		// a tbody mutation marks the new DataTables draw. Wait for processing
		// to finish before accepting either populated or explicit empty results.
		newDoc := b.navigation > before
		prefix := "false"
		if newDoc {
			prefix = "true"
		}
		e := b.evaluate(ctx, `(()=>{if(location.pathname.toLowerCase()!=="/home/search"||!(`+prefix+`||window.__boxerIndexDrawn))return "";const t=document.querySelector("#tblResults"),i=document.querySelector("#tblResults_info"),p=document.querySelector("#tblResults_processing");if(!t||!i||p&&getComputedStyle(p).display!=="none")return "";if(!i.textContent.trim()&&!t.querySelector("td.dataTables_empty"))return "";return t.outerHTML+i.outerHTML})()`, &markup)
		if transientCDPContext(e) {
			return false, nil
		}
		return markup != "", e
	})
	if e != nil {
		return nil, e
	}
	if len(markup) > 2<<20 {
		return nil, errors.New("Dutch Dog Data result table too large")
	}
	return html.Parse(strings.NewReader(markup))
}

// Each user-level browser action reserves the same DB-backed gate as ordinary
// HTTP requests. Static assets required for one page render are not separate
// search actions. Errors and Retry-After cool down the entire provider.
func (s *PublicRegistry) browserAction(ctx context.Context, action func(context.Context) error) (err error) {
	res, e := s.Gate.acquire(ctx)
	if e != nil {
		return e
	}
	delay, failures := s.crawlDelay, 0
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = errors.Join(err, s.Gate.finish(c, res, delay, failures))
	}()
	c, cancel := context.WithTimeout(ctx, sourceRequestTimeout)
	defer cancel()
	err = action(c)
	if err != nil {
		var h *browserHTTPError
		if errors.As(err, &h) {
			failures, delay = sourceBackoff(res.failures, h.status, retryAfter(h.retry, time.Now()))
		} else {
			failures, delay = sourceBackoff(res.failures, 0, 0)
		}
		delay = max(delay, s.crawlDelay)
	}
	return err
}
