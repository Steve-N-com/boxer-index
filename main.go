package main

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed schema.sql
var schema string

//go:embed web/*
var assets embed.FS

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
func secret(k string) string {
	if path := os.Getenv(k + "_FILE"); path != "" {
		b, e := os.ReadFile(path)
		if e != nil {
			fatalLog("read "+k+"_FILE",e)
		}
		return strings.TrimRight(string(b), "\r\n")
	}
	return os.Getenv(k)
}

type App struct {
	DB         *sql.DB
	User       string
	Auth       *passwordVerifier
	APIEnabled bool
	Registries []RegistryInfo
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func problem(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
func (a App) fail(w http.ResponseWriter, e error) {
	if errors.Is(e, sql.ErrNoRows) {
		problem(w, 404, "Record not found")
		return
	}
	if errors.Is(e, errConflict) {
		problem(w, 409, "Conflicting identity: use a verified registration or review existing dogs")
		return
	}
	slog.Error("database request failed", "error", safeLogError(e))
	problem(w, 500, "Database operation failed; check application logs")
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 20<<20)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		problem(w, 400, e.Error())
		return false
	}
	if e := d.Decode(new(any)); e != io.EOF {
		problem(w, 400, "Expected exactly one JSON value")
		return false
	}
	return true
}
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, e := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if e != nil || id < 1 {
		problem(w, 400, "Invalid ID")
		return 0, false
	}
	return id, true
}
func (a App) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		if r.URL.Path == "/healthz" {
			if e := a.DB.PingContext(r.Context()); e != nil {
				slog.Error("database health check failed", "error", safeLogError(e))
				http.Error(w, "unavailable", 503)
				return
			}
			w.Write([]byte("ok"))
			return
		}
		u, p, ok := r.BasicAuth()
		if !ok || u != a.User || !a.Auth.matches(r.Context(), p) {
			w.Header().Set("WWW-Authenticate", `Basic realm="Boxer Index", charset="UTF-8"`)
			http.Error(w, "Authentication required", 401)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			// Cross-origin HTML forms cannot send this custom header or application/json.
			// No CORS headers are sent, so a cross-site preflight cannot grant access.
			if r.Header.Get("X-Boxer-Request") != "1" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				problem(w, 403, "Invalid application request")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
func (a App) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/status", a.status)
	m.HandleFunc("GET /api/dogs", a.dogs)
	m.HandleFunc("GET /api/dogs/{id}", a.detail)
	m.HandleFunc("GET /api/dogs/{id}/pedigree", a.pedigree)
	m.HandleFunc("GET /api/dogs/{id}/merge/{other}", a.manualDogMerge)
	m.HandleFunc("POST /api/dogs/{id}/merge/{other}", a.manualDogMerge)
	m.HandleFunc("GET /api/dogs/{id}/manual", a.manualDogDetail)
	m.HandleFunc("POST /api/dogs/{id}/manual", a.manualDogSubmit)
	m.HandleFunc("GET /api/roots", a.roots)
	m.HandleFunc("POST /api/roots", a.saveRoot)
	m.HandleFunc("POST /api/roots/{id}/refresh", a.refresh)
	m.HandleFunc("POST /api/roots/{id}/remove", a.removeRoot)
	m.HandleFunc("GET /api/jobs", a.jobs)
	m.HandleFunc("POST /api/jobs/{id}/action", a.jobAction)
	m.HandleFunc("POST /api/jobs/action", a.bulkJobAction)
	m.HandleFunc("GET /api/manual-queries", a.manualList)
	m.HandleFunc("GET /api/manual-queries/{id}", a.manualDetail)
	m.HandleFunc("POST /api/manual-queries/{id}/paste", a.manualSubmit)
	m.HandleFunc("POST /api/manual-queries/{id}/dismiss", a.manualDismiss)
	m.HandleFunc("GET /api/conflicts", a.conflicts)
	m.HandleFunc("POST /api/conflicts/{id}/ack", a.ack)
	m.HandleFunc("POST /api/conflicts/{id}/resolve", a.resolveReview)
	m.HandleFunc("GET /api/sources", a.sources)
	m.HandleFunc("POST /api/import", a.importFile)
	f, _ := fs.Sub(assets, "web")
	m.Handle("GET /", http.FileServer(http.FS(f)))
	return requestLogging(a.middleware(m))
}
func (a App) status(w http.ResponseWriter, r *http.Request) {
	var dogs, roots, queued, running, failed, paused, cancelled, conflicts, catalogue, manual int
	e := a.DB.QueryRowContext(r.Context(), `SELECT
		(SELECT count(*) FROM dogs),
		(SELECT count(*) FROM roots WHERE enabled),
		count(*) FILTER (WHERE j.state='queued'),
		count(*) FILTER (WHERE j.state='running'),
		count(*) FILTER (WHERE j.state='failed'),
		count(*) FILTER (WHERE j.state='paused'),
		count(*) FILTER (WHERE j.state='cancelled'),
		(SELECT count(*) FROM conflicts WHERE NOT resolved),
		(SELECT count(*) FROM catalogue),
		(SELECT count(DISTINCT (dog_id,source)) FROM manual_query_coverage WHERE state='pending' AND coverage='')
		FROM jobs j JOIN roots r ON r.dog_id=j.root_id AND r.run=j.run`).Scan(&dogs, &roots, &queued, &running, &failed, &paused, &cancelled, &conflicts, &catalogue, &manual)
	if e != nil {
		a.fail(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"dogs": dogs, "roots": roots, "queued": queued, "running": running, "failed": failed, "paused": paused, "cancelled": cancelled, "conflicts": conflicts, "catalogue": catalogue, "manual_queries": manual, "api_enabled": a.APIEnabled, "public_registries": a.Registries})
}
func (a App) dogs(w http.ResponseWriter, r *http.Request) {
	p, e := parsePage(r, 200)
	if e != nil {
		problem(w, 400, e.Error())
		return
	}
	result, e := listDogs(r.Context(), a.DB, r.URL.Query().Get("q"), p)
	if e != nil {
		a.fail(w, e)
		return
	}
	writePage(w, p, result)
}
func (a App) detail(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	d, e := dogByID(ctx, a.DB, id)
	if e != nil {
		a.fail(w, e)
		return
	}
	parents := map[string]Dog{}
	for role, p := range map[string]*int64{"sire": d.SireID, "dam": d.DamID} {
		if p != nil {
			x, e := dogByID(ctx, a.DB, *p)
			if e != nil {
				a.fail(w, e)
				return
			}
			parents[role] = x
		}
	}
	rows, e := a.DB.QueryContext(ctx, "SELECT "+dogCols+" FROM dogs WHERE sire_id=$1 OR dam_id=$1 ORDER BY name", id)
	if e != nil {
		a.fail(w, e)
		return
	}
	children := []Dog{}
	for rows.Next() {
		x, e := scanDog(rows)
		if e != nil {
			rows.Close()
			a.fail(w, e)
			return
		}
		children = append(children, x)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		a.fail(w, e)
		return
	}
	rows, e = a.DB.QueryContext(ctx, "SELECT source,source_id,payload,observed_at FROM observations WHERE dog_id=$1 ORDER BY source,source_id", id)
	if e != nil {
		a.fail(w, e)
		return
	}
	observations := []map[string]any{}
	for rows.Next() {
		var s, sid string
		var raw []byte
		var date time.Time
		if e = rows.Scan(&s, &sid, &raw, &date); e != nil {
			rows.Close()
			a.fail(w, e)
			return
		}
		observations = append(observations, map[string]any{"source": s, "source_id": sid, "payload": json.RawMessage(raw), "observed_at": date})
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		a.fail(w, e)
		return
	}
	locations, e := dogSourceLocations(ctx, a.DB, id)
	if e != nil {
		a.fail(w, e)
		return
	}
	var root *Root
	rr, e := getRoot(ctx, a.DB, id)
	if e == nil {
		root = &rr
	} else if !errors.Is(e, sql.ErrNoRows) {
		a.fail(w, e)
		return
	}
	seedID, e := dutchSeed(ctx, a.DB, id)
	if e != nil {
		a.fail(w, e)
		return
	}
	seedURL := ""
	if seedID != "" {
		seedURL = dutchOrigin + dutchDetails + seedID
	}
	cdfID, e := cdfSeed(ctx, a.DB, id)
	if e != nil {
		a.fail(w, e)
		return
	}
	cdfURL := ""
	if cdfID != "" {
		cdfURL = cdfOrigin + cdfDetails + cdfID
	}
	sccID, e := sccSeed(ctx, a.DB, id)
	if e != nil {
		a.fail(w, e)
		return
	}
	sccURL := ""
	if sccID != "" {
		sccURL = sccOrigin + sccDogPath + sccID
	}
	wdID,e:=wdSeed(ctx,a.DB,id)
	if e!=nil{a.fail(w,e);return}
	baID,e:=baSeed(ctx,a.DB,id)
	if e!=nil{a.fail(w,e);return}
	var pendingConflicts int64
	if e = a.DB.QueryRowContext(ctx, "SELECT count(*) FROM conflicts WHERE dog_id=$1 AND NOT resolved", id).Scan(&pendingConflicts); e != nil {
		a.fail(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"pending_conflicts": pendingConflicts, "breed_archive_url":baProfileURL(baID), "working_dog_url":wdProfileURL(wdID),"centrale_canine_url": sccURL, "chiens_de_france_url": cdfURL, "dutch_dog_data_url": seedURL, "dog": d, "parents": parents, "children": children, "observations": observations, "source_locations": locations, "root": root})
}
func (a App) roots(w http.ResponseWriter, r *http.Request) {
	rows, e := a.DB.QueryContext(r.Context(), "SELECT "+rootCols+" FROM roots r JOIN dogs d ON d.id=r.dog_id ORDER BY d.name")
	if e != nil {
		a.fail(w, e)
		return
	}
	defer rows.Close()
	list := []Root{}
	for rows.Next() {
		x, e := scanRoot(rows)
		if e != nil {
			a.fail(w, e)
			return
		}
		list = append(list, x)
	}
	if e = rows.Err(); e != nil {
		a.fail(w, e)
		return
	}
	writeJSON(w, 200, list)
}
func (a App) saveRoot(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Root     Root    `json:"root"`
		Ref      Ref     `json:"dog"`
		DutchURL *string `json:"dutch_dog_data_url"`
		CDFURL *string `json:"chiens_de_france_url"`
		SCCURL *string `json:"centrale_canine_url"`
		WDURL *string `json:"working_dog_url"`
		BAURL *string `json:"breed_archive_url"`
	}
	if !decode(w, r, &in) {
		return
	}
	seedID := ""
	if in.DutchURL != nil && strings.TrimSpace(*in.DutchURL) != "" {
		seedID = dutchProfileID(*in.DutchURL, false)
		if seedID == "" {
			problem(w, 400, "Enter a Dutch Dog Data profile URL: https://www.dutchdogdata.nl/Home/Details/<id>")
			return
		}
	}
	cdfID := ""
	if in.CDFURL != nil && strings.TrimSpace(*in.CDFURL) != "" {
		cdfID = cdfProfileID(*in.CDFURL, false)
		if cdfID == "" {
			problem(w, 400, "Enter a Chiens de France Boxer profile URL: https://www.chiens-de-france.com/chien/<id>")
			return
		}
	}
	sccID := ""
	if in.SCCURL != nil && strings.TrimSpace(*in.SCCURL) != "" {
		sccID = sccProfileID(*in.SCCURL, false)
		if sccID == "" {
			problem(w, 400, "Enter a Centrale Canine dog profile URL: https://www.centrale-canine.fr/lofselect/chien/<name>-<id>")
			return
		}
	}
	wdID:=""
	if in.WDURL!=nil&&strings.TrimSpace(*in.WDURL)!=""{
		wdID=wdPathID(*in.WDURL,false)
		if wdID==""{problem(w,400,"Enter a Working-Dog profile URL: https://en.working-dog.com/dogs-details/<id>/<name>");return}
	}
	baID:=""
	if in.BAURL!=nil&&strings.TrimSpace(*in.BAURL)!=""{
		baID=baPathID(*in.BAURL,false)
		if baID==""{problem(w,400,"Enter a Breed Archive Boxer profile URL: https://boxer.breedarchive.com/animal/view/<name>-<uuid>");return}
	}
	if e := validateRoot(in.Root); e != nil {
		problem(w, 400, e.Error())
		return
	}
	ctx := r.Context()
	tx, e := a.DB.BeginTx(ctx, nil)
	if e != nil {
		a.fail(w, e)
		return
	}
	defer tx.Rollback()
	if e = lock(ctx, tx); e != nil {
		a.fail(w, e)
		return
	}
	if in.Root.DogID == 0 {
		if e = validRef(in.Ref); e != nil {
			problem(w, 400, e.Error())
			return
		}
		// A deliberately selected existing dog must use its internal ID, not name alone.
		in.Root.DogID, e = resolve(ctx, tx, "", in.Ref, 0)
	} else if in.Ref.Name != "" {
		// Optional verified details allow a user to resolve a name-only seed.
		_, e = resolve(ctx, tx, "", in.Ref, in.Root.DogID)
	}
	if e != nil {
		a.fail(w, e)
		return
	}
	for _, seed := range []struct {
		provided *string
		source, id string
	}{
		{in.DutchURL, dutchSource, seedID},
		{in.CDFURL, cdfSource, cdfID},
		{in.SCCURL, sccSource, sccID},
		{in.WDURL, wdSource, wdID},
		{in.BAURL, baSource, baID},
	} {
		if seed.provided == nil {
			continue
		}
		if e = setRegistrySeed(ctx, tx, in.Root.DogID, seed.source, seed.id); e != nil {
			a.fail(w, e)
			return
		}
	}
	if e = putRoot(ctx, tx, in.Root); e != nil {
		a.fail(w, e)
		return
	}
	if e = tx.Commit(); e != nil {
		a.fail(w, e)
		return
	}
	slog.Info("indexing root saved", "dog_id", in.Root.DogID, "enabled", in.Root.Enabled, "ancestors", in.Root.Ancestors, "ancestor_limit", in.Root.AncestorLimit, "missing_ancestors_only", in.Root.MissingAncestorsOnly, "offspring", in.Root.Offspring, "offspring_limit", in.Root.OffspringLimit, "refresh_hours", in.Root.RefreshHours)
	writeJSON(w, 200, map[string]any{"dog_id": in.Root.DogID})
}
// A root is an indexing configuration, not the canonical dog. Its jobs and
// manual requests cascade with the root; all dog data and source evidence stay.
func (a App) removeRoot(w http.ResponseWriter, r *http.Request) {
 id, ok := pathID(w, r)
 if !ok { return }
 ctx := r.Context()
 tx, e := a.DB.BeginTx(ctx, nil)
 if e != nil { a.fail(w,e); return }
 defer tx.Rollback()
 if e = lock(ctx,tx); e != nil { a.fail(w,e); return }
 result,e := tx.ExecContext(ctx,"DELETE FROM roots WHERE dog_id=$1",id)
 if e != nil { a.fail(w,e); return }
 n,e := result.RowsAffected()
 if e != nil { a.fail(w,e); return }
 if n == 0 { problem(w,404,"Indexing root not found"); return }
 if e = tx.Commit(); e != nil { a.fail(w,e); return }
 logger(ctx).Info("indexing root removed", "dog_id",id)
 writeJSON(w,200,map[string]bool{"ok":true})
}

func (a App) refresh(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	tx, e := a.DB.BeginTx(ctx, nil)
	if e != nil {
		a.fail(w, e)
		return
	}
	defer tx.Rollback()
	if e = lock(ctx, tx); e != nil {
		a.fail(w, e)
		return
	}
	rr, e := getRoot(ctx, tx, id)
	if e != nil {
		a.fail(w, e)
		return
	}
	if !rr.Enabled {
		problem(w, 409, "Enable indexing first")
		return
	}
	if e = startRun(ctx, tx, id); e != nil {
		a.fail(w, e)
		return
	}
	if e = tx.Commit(); e != nil {
		a.fail(w, e)
		return
	}
	slog.Info("manual indexing refresh queued", "dog_id", id)
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (a App) jobs(w http.ResponseWriter, r *http.Request) {
	p, e := parsePage(r, 300)
	if e != nil {
		problem(w, 400, e.Error())
		return
	}
	result, e := listJobs(r.Context(), a.DB, p)
	if e != nil {
		a.fail(w, e)
		return
	}
	writePage(w, p, result)
}
func (a App) conflicts(w http.ResponseWriter, r *http.Request) {
	p, e := parsePage(r, 200)
	if e != nil {
		problem(w, 400, e.Error())
		return
	}
	result, e := listConflicts(r.Context(), a.DB, r.URL.Query().Get("q"), r.URL.Query().Get("type"), p)
	if e != nil {
		a.fail(w, e)
		return
	}
	if p.legacy {
		writeJSON(w, 200, result.Items)
		return
	}
	writeJSON(w, 200, result)
}
func (a App) ack(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	res, e := a.DB.ExecContext(r.Context(), "UPDATE conflicts SET resolved=true,resolution='acknowledged',resolved_at=now() WHERE id=$1 AND NOT resolved", id)
	if e != nil {
		a.fail(w, e)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		problem(w, 404, "Conflict not found")
		return
	}
	slog.Info("identity conflict acknowledged", "conflict_id", id)
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (a App) sources(w http.ResponseWriter, r *http.Request) {
	rows, e := a.DB.QueryContext(r.Context(), "SELECT source,count(*) FROM catalogue GROUP BY source ORDER BY source")
	if e != nil {
		a.fail(w, e)
		return
	}
	defer rows.Close()
	list := []map[string]any{}
	for rows.Next() {
		var s string
		var n int
		if e = rows.Scan(&s, &n); e != nil {
			a.fail(w, e)
			return
		}
		list = append(list, map[string]any{"source": s, "count": n})
	}
	if e = rows.Err(); e != nil {
		a.fail(w, e)
		return
	}
	writeJSON(w, 200, list)
}
func (a App) importFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Source   string `json:"source"`
		Filename string `json:"filename"`
		Format   string `json:"format"`
		Data     string `json:"data"`
	}
	if !decode(w, r, &in) {
		return
	}
	var records []Record
	var e error
	switch in.Format {
	case "csv":
		if in.Source == cediaSource {records,e=parseCediaCSV(in.Data)} else {records,e=parseCSV(strings.NewReader(in.Data))}
	case "json":
		records, e = parseCatalogueJSON(in.Data)
	default:
		e = errors.New("format must be csv or json")
	}
	if e != nil {
		problem(w, 400, e.Error())
		return
	}
	if e = sourceName(in.Source); e != nil {
		problem(w, 400, e.Error())
		return
	}
	generated, e := prepareCatalogueRecords(records)
	if e != nil {
		problem(w, 400, e.Error())
		return
	}
	filename, e := sourceFilename(in.Filename)
	if e != nil {
		problem(w, 400, e.Error())
		return
	}
	ctx := r.Context()
	tx, e := a.DB.BeginTx(ctx, nil)
	if e != nil {
		a.fail(w, e)
		return
	}
	defer tx.Rollback()
	if e = catalogueImport(ctx, tx, in.Source, filename, records); e != nil {
		a.fail(w, e)
		return
	}
	if e = tx.Commit(); e != nil {
		a.fail(w, e)
		return
	}
	slog.Info("catalogue import committed", "records", len(records), "generated_ids", generated, "format", in.Format)
	writeJSON(w, 200, map[string]int{"count": len(records), "generated_ids": generated})
}
func main() {
	service := "app"
	if len(os.Args) == 2 && os.Args[1] == "registry-browser" { service = "registry-browser" }
	if e := configureLogging(service, os.Getenv("LOG_LEVEL"), os.Stdout); e != nil { fatalLog("service startup failed",e) }
	slog.Info("service starting", "log_level", env("LOG_LEVEL", "INFO"))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if len(os.Args) == 2 && os.Args[1] == "registry-browser" {
		if e := serveRegistryBrowser(ctx); e != nil {
			fatalLog("service startup failed",e)
		}
		return
	}
	dsn, e := databaseDSN()
	if e != nil {
		fatalLog("service startup failed",e)
	}
	pass := secret("APP_PASSWORD")
	if len(pass) < 12 {
		fatalLog("APP_PASSWORD (at least 12 characters) or APP_PASSWORD_FILE is required",nil)
	}
	auth, e := newPasswordVerifier(pass)
	if e != nil {
		fatalLog("initialize password verifier",e)
	}
	pass = "" // The application retains the derived verifier, not the configured password.
	db, e := sql.Open("postgres", dsn)
	if e != nil {
		fatalLog("service startup failed",e)
	}
	defer db.Close()
	db.SetMaxOpenConns(12)
	db.SetMaxIdleConns(4)
	slog.Info("connecting to PostgreSQL")
	for i := 0; ; i++ {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		e = db.PingContext(c)
		cancel()
		if e == nil {
			break
		}
		if i == 0 || (i+1)%10 == 0 { slog.Warn("database not ready", "attempt", i+1, "error", safeLogError(e)) }
		if i >= 59 || ctx.Err() != nil {
			fatalLog("database unavailable",e)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
	slog.Info("database connected; applying schema")
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		fatalLog("service startup failed",e)
	}
	if e = lock(ctx, tx); e != nil {
		fatalLog("service startup failed",e)
	}
	if _, e = tx.ExecContext(ctx, schema); e != nil {
		fatalLog("service startup failed",e)
	}
	if e = tx.Commit(); e != nil {
		fatalLog("service startup failed",e)
	}
	slog.Info("database schema ready")
	pacing, e := parseSourcePacing(os.Getenv("SOURCE_API_MIN_DELAY"), os.Getenv("SOURCE_API_MAX_DELAY"))
	if e != nil {
		fatalLog("service startup failed",e)
	}
	connector := newConnector(os.Getenv("SOURCE_API_URL"), secret("SOURCE_API_TOKEN"))
	connector.Gate = &sourceGate{DB: db, Pacing: pacing}
	slog.Info("online request pacing configured", "minimum", pacing.Min, "maximum", pacing.Max, "authorised_api_enabled", connector.Base != "")
	registries, registryInfos, e := configureRegistries(db, pacing, os.Getenv("PUBLIC_REGISTRIES"))
	if e != nil {
		fatalLog("service startup failed",e)
	}
	for _, registry := range registries { slog.Info("public registry enabled", "source", registry.Info.ID) }
	slog.Info("public registry configuration ready", "enabled_count", len(registries), "isolated_browser", os.Getenv("DUTCH_BROWSER_ADDR") != "")
	a := App{Registries: registryInfos, DB: db, User: env("APP_USER", "admin"), Auth: auth, APIEnabled: connector.Base != ""}
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); Worker{DB: db, Connector: connector, Registries: registries}.Run(ctx) }()
	server := &http.Server{Addr: env("LISTEN_ADDR", ":8080"), Handler: a.routes(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 60 * time.Second, WriteTimeout: 120 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		slog.Info("HTTP server listening", "address", server.Addr)
		if e := server.ListenAndServe(); e != nil && !errors.Is(e, http.ErrServerClosed) {
			slog.Error("HTTP server failed", "error", safeLogError(e))
			stop()
		}
	}()
	<-ctx.Done()
	slog.Info("shutdown requested")
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if e := server.Shutdown(shutdown); e != nil { slog.Error("HTTP shutdown failed", "error", safeLogError(e)) }
	select {
	case <-workerDone:
		slog.Info("service stopped")
	case <-shutdown.Done():
		slog.Warn("worker shutdown deadline exceeded")
	}
}
