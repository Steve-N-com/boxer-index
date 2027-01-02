package main

// Operational logs go to the container's standard output. Context fields
// correlate a job with its sources without publishing dog names, registration
// numbers, full URLs, request data, credentials or CDP messages.
import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/lib/pq"
)

const levelTrace = slog.LevelDebug - 4

func configureLogging(service, value string, out io.Writer) error {
	var level slog.Level
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "", "INFO":
		level = slog.LevelInfo
	case "TRACE":
		level = levelTrace
	case "DEBUG":
		level = slog.LevelDebug
	case "WARN", "WARNING":
		level = slog.LevelWarn
	case "ERROR":
		level = slog.LevelError
	default:
		return errors.New("LOG_LEVEL must be TRACE, DEBUG, INFO, WARN or ERROR")
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: level, ReplaceAttr: func(groups []string,a slog.Attr) slog.Attr {
		if len(groups)==0 && a.Key==slog.LevelKey && a.Value.Any()==levelTrace {return slog.String(slog.LevelKey,"TRACE")}
		return a
	}})).With("service", service))
	return nil
}

type jobLogKey struct{}

func jobLogContext(ctx context.Context, job Job) context.Context {
	return context.WithValue(ctx, jobLogKey{}, job)
}

func logger(ctx context.Context) *slog.Logger {
	l := slog.Default()
	if j,ok:=ctx.Value(jobLogKey{}).(Job);ok {
		l=l.With("job_id",j.ID,"root_id",j.RootID,"dog_id",j.DogID,"direction",j.Direction,"depth",j.Depth,"attempt",j.Attempts)
	}
	return l
}

// Strip URLs (including userinfo, paths and query strings), quoted untrusted
// values and secret assignments. Wrapped network/SQL errors are classified
// rather than dumping remote error details, SQL values or connection strings.
var logURL = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
var logQuoted = regexp.MustCompile(`"[^"\r\n]*"|'[^'\r\n]*'`)
var logHeader = regexp.MustCompile(`(?i)\b(?:authorization|proxy-authorization|cookie|set-cookie)\s*[:=]\s*.*$`)
var logBearer = regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+[A-Za-z0-9._~+/-]+=*`)
var logSecret = regexp.MustCompile(`(?i)\b(password|passwd|token|authorization|cookie|secret|api[_-]?key)\s*[:=]\s*[^\s,;]+`)

func safeLogError(err error) string {
	if err==nil{return ""}
	if group,ok:=err.(interface{Unwrap() []error});ok {
		var messages []string
		for _,part:=range group.Unwrap(){messages=append(messages,safeLogError(part))}
		return strings.Join(messages,"; ")
	}
	var db *pq.Error
	if errors.As(err,&db){return fmt.Sprintf("PostgreSQL %s (%s)", db.Code.Name(),db.Code)}
	var cdp *cdpCommandError
	if errors.As(err,&cdp){return cdp.diagnostic()}
	var u *url.Error
	if errors.As(err,&u){return u.Op+": "+safeLogError(u.Err)}
	var n *net.OpError
	if errors.As(err,&n){return n.Op+": "+safeLogError(n.Err)}
	var path *os.PathError
	if errors.As(err,&path){return path.Op+": "+safeLogError(path.Err)}
	msg:=strings.Join(strings.Fields(err.Error())," ")
	msg=logHeader.ReplaceAllString(msg,"[redacted-header]")
	msg=logBearer.ReplaceAllString(msg,"[redacted-credential]")
	msg=logURL.ReplaceAllString(msg,"[redacted-url]")
	msg=logQuoted.ReplaceAllString(msg,"[redacted-value]")
	msg=logSecret.ReplaceAllString(msg,"[redacted-secret]")
	if len(msg)>600{msg=msg[:600]+"…"}
	return msg
}

// Only log a category for a registry path. Profiles can embed a dog's name,
// so merely removing query strings is not sufficient.
func registryOperation(path string) string {
	p:=strings.ToLower(path)
	switch {
	case p=="/robots.txt":return "robots"
	case strings.Contains(p,"offspring")||strings.Contains(p,"descendance"):return "offspring"
	case strings.Contains(p,"search")||strings.Contains(p,"recherche")||p=="/chiens":return "search"
	case strings.Contains(p,"affiche_"):return "listing"
	case strings.Contains(p,"pedigree")||strings.Contains(p,"details")||strings.Contains(p,"chien/")||strings.Contains(p,"hund.php")||strings.HasPrefix(p,baDetails):return "profile"
	default:return "page"
	}
}

// Use matched route patterns, not raw request paths or query strings.
type statusWriter struct {
	http.ResponseWriter
	status int
}
func (w *statusWriter) WriteHeader(status int){
	if w.status!=0{return}
	w.status=status
	w.ResponseWriter.WriteHeader(status)
}
func (w *statusWriter) Write(data []byte)(int,error){
	if w.status==0{w.WriteHeader(http.StatusOK)}
	return w.ResponseWriter.Write(data)
}
func (w *statusWriter) Unwrap() http.ResponseWriter{return w.ResponseWriter}

func requestLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		start:=time.Now()
		sw:=&statusWriter{ResponseWriter:w}
		next.ServeHTTP(sw,r)
		if sw.status==0{sw.status=http.StatusOK}
		route:=r.Pattern
		if route=="" {
			switch {
			case r.URL.Path=="/healthz":route="/healthz"
			case strings.HasPrefix(r.URL.Path,"/api/"):route="/api/…"
			default:route="web"
			}
		}
		if r.URL.Path=="/healthz" && sw.status<400{return}
		method:=r.Method
		switch method {case "GET","HEAD","POST","PUT","PATCH","DELETE","OPTIONS":default:method="OTHER"}
		fields:=[]any{"method",method,"route",route,"status",sw.status,"duration",time.Since(start)}
		switch {
		case sw.status>=500:slog.Error("HTTP request failed",fields...)
		case sw.status>=400:slog.Warn("HTTP request rejected",fields...)
		case method!="GET"&&method!="HEAD":slog.Info("HTTP request completed",fields...)
		default:slog.Debug("HTTP request completed",fields...)
		}
	})
}

func searchAction(registration bool) string {
	if registration{return "search-registration"}
	return "search-name"
}

func fatalLog(message string, err error) {
	if err != nil {slog.Error(message,"error",safeLogError(err))} else {slog.Error(message)}
	os.Exit(1)
}
