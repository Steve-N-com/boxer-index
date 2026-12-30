package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Chromium's remote debugging protocol is carried over private anonymous
// pipes. Only the dedicated registry-browser container may disable its
// internal sandbox: it has no secrets, capabilities, external network,
// writable root filesystem or published ports.
type chromiumProcess struct {
	in, out *os.File
	cmd     *exec.Cmd
	profile string
	cancel  context.CancelFunc
	done    chan struct{}
	mu      sync.Mutex
	err     error
	stderr  *boundedBrowserLog
}

type boundedBrowserLog struct {
	mu   sync.Mutex
	data []byte
}

func (l *boundedBrowserLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.data = append(l.data, p...)
	if len(l.data) > 8192 {
		l.data = append([]byte(nil), l.data[len(l.data)-8192:]...)
	}
	return len(p), nil
}
func (l *boundedBrowserLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Startup diagnostics contain browser errors only; never log search queries.
	return strings.TrimSpace(string(l.data))
}

func startChromium(ctx context.Context, isolated bool) (*chromiumProcess, error) {
	var bin string
	for _, candidate := range []string{"chromium-browser", "chromium", "google-chrome"} {
		if p, e := exec.LookPath(candidate); e == nil {
			bin = p
			break
		}
	}
	if bin == "" {
		return nil, errors.New("Chromium executable unavailable")
	}
	dir, e := os.MkdirTemp("", "boxer-chromium-")
	if e != nil {
		return nil, e
	}
	c, cancel := context.WithCancel(ctx)
	p := &chromiumProcess{profile: dir, cancel: cancel, done: make(chan struct{}), stderr: &boundedBrowserLog{}}
	a, in, e := os.Pipe()
	if e != nil {
		cancel()
		os.RemoveAll(dir)
		return nil, e
	}
	out, z, e := os.Pipe()
	if e != nil {
		a.Close()
		in.Close()
		cancel()
		os.RemoveAll(dir)
		return nil, e
	}
	p.in, p.out = in, out
	args := []string{"--headless", "--remote-debugging-pipe", "--user-data-dir=" + dir, "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-component-update", "--disable-default-apps", "--disable-sync", "--disable-extensions", "--disable-dev-shm-usage", "--disable-gpu", "--user-agent=" + registryUA}
	if isolated {
		args = append(args, "--no-sandbox")
	}
	args = append(args, "about:blank")
	p.cmd = exec.CommandContext(c, bin, args...)
	// A dedicated process group ensures renderer children are also terminated.
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p.cmd.Cancel = func() error {
		if p.cmd.Process == nil {
			return os.ErrProcessDone
		}
		e := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(e, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return e
	}
	p.cmd.WaitDelay = 2 * time.Second
	p.cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "XDG_CONFIG_HOME=" + filepath.Join(dir, "config"), "XDG_CACHE_HOME=" + filepath.Join(dir, "cache"), "LANG=C.UTF-8"}
	p.cmd.ExtraFiles = []*os.File{a, z}
	p.cmd.Stderr = p.stderr
	e = p.cmd.Start()
	a.Close()
	z.Close()
	if e != nil {
		p.in.Close()
		p.out.Close()
		cancel()
		os.RemoveAll(dir)
		return nil, fmt.Errorf("start Chromium: %w", e)
	}
	go func() {
		e := p.cmd.Wait()
		p.mu.Lock()
		p.err = e
		p.mu.Unlock()
		close(p.done)
	}()
	return p, nil
}
func (p *chromiumProcess) close() {
	p.cancel()
	p.in.Close()
	p.out.Close()
	<-p.done
	_ = os.RemoveAll(p.profile)
}
func chromiumDiagnostic(raw string) string {
	d:=strings.ToLower(raw)
	for _,item:=range []struct{pattern,reason string}{
		{"no usable sandbox","no usable sandbox"},
		{"failed to move to new namespace","namespace creation failed"},
		{"operation not permitted","operation not permitted"},
		{"permission denied","permission denied"},
		{"error while loading shared libraries","missing shared library"},
		{"devtools","DevTools startup problem"},
		{"dbus","D-Bus startup diagnostic"},
	}{
		if strings.Contains(d,item.pattern){return item.reason}
	}
	return "no recognised startup diagnostic"
}
func (p *chromiumProcess) startupError(e error) error {
	select {
	case <-p.done:
		p.mu.Lock()
		defer p.mu.Unlock()
		return fmt.Errorf("Chromium exited during startup: %s: %s", safeLogError(p.err), chromiumDiagnostic(p.stderr.String()))
	default:
	}
	return fmt.Errorf("Chromium startup: %w", e)
}

const registryBrowserPort = ":9230"

// The service never receives registry credentials or requests from the public
// internet. It bridges CDP bytes to one ephemeral Chromium process; the app
// fulfils every allowed browser HTTP request through its fixed-origin client.
func serveRegistryBrowser(ctx context.Context) error {
	if os.Geteuid() == 0 {
		return errors.New("registry-browser must run as non-root")
	}
	if os.Getenv("REGISTRY_BROWSER_ISOLATED") != "1" {
		return errors.New("registry-browser requires isolated service configuration")
	}
	ln, e := net.Listen("tcp", registryBrowserPort)
	if e != nil {
		return e
	}
	defer ln.Close()
	go func() { <-ctx.Done(); ln.Close() }()
	slog.Info("isolated registry browser listening on private service network","port",registryBrowserPort)
	defer slog.Info("registry browser listener stopped")
	for {
		conn, e := ln.Accept()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		// Only one browser process at a time; the database request gate also
		// serializes the application's online operations.
		serveBrowserConnection(ctx, conn)
	}
}
var browserSessionSequence atomic.Uint64

func serveBrowserConnection(ctx context.Context, conn net.Conn) {
	l:=slog.With("browser_session",browserSessionSequence.Add(1))
	l.Info("browser session accepted")

	defer conn.Close()
	c, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	started := time.Now()
	p, e := startChromium(c, true)
	if e != nil {
		l.Error("Chromium process launch failed","error",safeLogError(e))
		l.Info("browser session closed","reason","launch failed","duration",time.Since(started))
		return
	}
	// Closing either connection direction must cancel the child and unblock
	// the other copy, including when a client disconnects mid-search.
	l.Info("Chromium process launched","pid",p.cmd.Process.Pid,"duration",time.Since(started))
	type copyResult struct{direction string;bytes int64;err error}
	finished := make(chan copyResult, 2)
	go func() { n,e:=io.Copy(p.in,conn); finished<-copyResult{"app-to-chromium",n,e} }()
	go func() { n,e:=io.Copy(conn,p.out); finished<-copyResult{"chromium-to-app",n,e} }()
	reason:="client disconnected"

	select {
	case result:=<-finished:
		l.Debug("browser relay closed","direction",result.direction,"bytes",result.bytes)
		if result.direction=="chromium-to-app" && result.err==nil {
			reason="Chromium output pipe closed"
			l.Warn("Chromium output pipe closed before session ended")
		}
		if result.err!=nil && !errors.Is(result.err,net.ErrClosed) && !errors.Is(result.err,os.ErrClosed){
			l.Warn("browser relay error","direction",result.direction,"error",safeLogError(result.err))
			reason="relay error"
		}
	case <-p.done:
		reason="Chromium exited"
		if time.Since(started)<5*time.Second {
			l.Error("Chromium exited unexpectedly","error",safeLogError(p.startupError(errors.New("process exited"))))
		}else{
			p.mu.Lock()
			exitErr:=p.err
			p.mu.Unlock()
			l.Error("Chromium exited unexpectedly","error",safeLogError(exitErr))
		}
	case <-c.Done():
		if ctx.Err()!=nil{reason="service shutdown"}else{reason="session timeout"}
	}
	// A pipe EOF can win the select just before the process-exit event.
	// Report unexpected exit if it is already observable before cancellation.
	if reason=="client disconnected" || reason=="Chromium output pipe closed" {
		select {
		case <-p.done:
			p.mu.Lock()
			exitErr:=p.err
			p.mu.Unlock()
			reason="Chromium exited"
			l.Error("Chromium exited before session ended","error",safeLogError(exitErr))
		default:
		}
	}
	conn.Close()
	p.close()
	// Do not log browser stderr after a search has begun: URLs can contain
	// names or registration numbers.
	if c.Err() != nil && ctx.Err() == nil {
		l.Warn("registry browser session timed out")
	}
	l.Info("browser session closed","reason",reason,"duration",time.Since(started))
}
