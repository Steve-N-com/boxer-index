package main

// Chromium is used only for the public Dutch Dog Data search form, because
// its result table is populated by JavaScript. CDP uses anonymous local pipes
// rather than exposing a debugging TCP port. The Chromium sandbox stays on.
import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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
	cmd        *exec.Cmd
	cancel     context.CancelFunc
	profile    string
	in         *os.File
	out        *os.File
	messages   chan cdpMessage
	readErr    chan error
	session    string
	seq        int
	navigation int
	blocked    error
}

func newDutchBrowser(ctx context.Context, s *PublicRegistry) (*dutchBrowser, error) {
	bin, err := exec.LookPath("chromium-browser")
	if err != nil {
		bin, err = exec.LookPath("chromium")
	}
	if err != nil {
		bin, err = exec.LookPath("google-chrome")
	}
	if err != nil {
		return nil, errors.New("Chromium executable unavailable for Dutch Dog Data automatic search")
	}
	dir, err := os.MkdirTemp("", "boxer-chromium-")
	if err != nil {
		return nil, err
	}
	c, cancel := context.WithCancel(ctx)
	b := &dutchBrowser{registry: s, cancel: cancel, profile: dir, messages: make(chan cdpMessage, 32), readErr: make(chan error, 1)}
	// Chrome reads commands from descriptor 3 and writes events to descriptor 4.
	childIn, in, e := os.Pipe()
	if e != nil {
		b.close()
		return nil, e
	}
	childOutR, childOut, e := os.Pipe()
	if e != nil {
		childIn.Close()
		in.Close()
		b.close()
		return nil, e
	}
	b.in, b.out = in, childOutR
	b.cmd = exec.CommandContext(c, bin, "--headless", "--remote-debugging-pipe", "--user-data-dir="+dir, "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-component-update", "--disable-default-apps", "--disable-sync", "--disable-extensions", "--disable-dev-shm-usage", "--user-agent="+registryUA, "about:blank")
	// Do not pass database credentials, adapter tokens, or the app's environment
	// to the browser. No --no-sandbox, privilege/capability changes or TLS bypass.
	b.cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "XDG_CONFIG_HOME=" + filepath.Join(dir, "config"), "XDG_CACHE_HOME=" + filepath.Join(dir, "cache"), "LANG=C.UTF-8"}
	b.cmd.ExtraFiles = []*os.File{childIn, childOut}
	e = b.cmd.Start()
	childIn.Close()
	childOut.Close()
	if e != nil {
		b.close()
		return nil, errors.New("cannot start sandboxed Chromium for Dutch Dog Data")
	}
	go b.read(c)
	var target struct {
		TargetID string `json:"targetId"`
	}
	start, done := context.WithTimeout(ctx, 10*time.Second)
	defer done()
	if e = b.call(start, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &target); e != nil {
		b.close()
		return nil, fmt.Errorf("sandboxed Chromium startup failed: %w", e)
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
	if b.in != nil {
		b.in.Close()
	}
	if b.out != nil {
		b.out.Close()
	}
	if b.cmd != nil && b.cmd.Process != nil {
		_ = b.cmd.Wait()
	}
	if b.profile != "" {
		_ = os.RemoveAll(b.profile)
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
			if msg.Method != "" && msg.Session == b.session {
				if e = b.event(msg); e != nil {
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
func (b *dutchBrowser) event(msg cdpMessage) error {
	switch msg.Method {
	case "Fetch.requestPaused":
		var p struct {
			RequestID    string `json:"requestId"`
			ResourceType string `json:"resourceType"`
			Request      struct {
				URL    string `json:"url"`
				Method string `json:"method"`
			} `json:"request"`
		}
		if e := json.Unmarshal(msg.Params, &p); e != nil {
			return e
		}
		if b.allowed(p.Request.URL, p.ResourceType) && (p.Request.Method == "GET" || p.Request.Method == "POST" || p.Request.Method == "HEAD") {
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
	value, _ := json.Marshal(query)
	var ok bool
	before := b.navigation
	// The first search navigates to /Home/Search. Subsequent searches
	// redraw the table on that same page. Observe the actual tbody redraw
	// so a second search cannot accidentally consume stale previous rows.
	expr := `(()=>{const input=document.querySelector("#searchBox .query-form-control"),button=document.querySelector("#searchBox .btn-search"); if(!input||!button)return false;
	if(window.__boxerIndexObserver)window.__boxerIndexObserver.disconnect();
	window.__boxerIndexDrawn=false;
	const table=document.querySelector("#tblResults");
	if(table){window.__boxerIndexObserver=new MutationObserver(records=>{if(records.some(r=>r.target.nodeType===1&&(r.target.closest("tbody")||[...r.addedNodes,...r.removedNodes].some(n=>n.nodeName==="TBODY"))))window.__boxerIndexDrawn=true;});window.__boxerIndexObserver.observe(table,{childList:true,subtree:true});}
	input.value=` + string(value) + `;input.dispatchEvent(new Event("input",{bubbles:true}));input.dispatchEvent(new Event("change",{bubbles:true}));setTimeout(()=>button.click(),0);return true})()`
	if e := b.evaluate(ctx, expr, &ok); e != nil {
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
