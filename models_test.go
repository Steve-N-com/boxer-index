package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestNormalize(t *testing.T) {
	if normalize("Ch. VAN 't Hof-12") != "chvanthof12" {
		t.Fatal("normalization")
	}
	if normalize("Ö") != "ö" {
		t.Fatal("accent not retained")
	}
}
func TestIdentity(t *testing.T) {
	d := Dog{Name: "Milo", DOB: "2020-05-01", Sex: "M", Registrations: []Ref{{Registry: "NHSB", Registration: "123-45"}}}
	for _, tc := range []struct {
		r    Ref
		want bool
	}{
		{Ref{Name: "Alias", Registry: "nhsb", Registration: "12345"}, true},
		{Ref{Name: "MILO", DOB: "2020-05-01"}, true},
		{Ref{Name: "Milo"}, false},
		{Ref{Name: "Milo", DOB: "2020-05-01", Sex: "F"}, false},
	} {
		if identityMatch(d, tc.r) != tc.want {
			t.Fatalf("match %+v", tc)
		}
	}
}
func TestCandidates(t *testing.T) {
	d := Dog{Name: "Milo"}
	a := Sourced{Source: "a", Record: Record{Ref: Ref{ID: "1", Name: "Milo", DOB: "2020-01-01"}}}
	b := Sourced{Source: "b", Record: Record{Ref: Ref{ID: "2", Name: "MILO", DOB: "2020-01-01"}}}
	if selected, bad := exactCandidates(d, []Sourced{a, b}, nil); bad || len(selected) != 2 {
		t.Fatal("matching corroborated candidates should resolve")
	}
	b.Record.DOB = "2021-01-01"
	if selected, bad := exactCandidates(d, []Sourced{a, b}, nil); !bad || len(selected) != 0 {
		t.Fatal("different dates must be ambiguous")
	}
}
func TestCSV(t *testing.T) {
	b, e := os.Open("examples/second-source.csv")
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	rs, e := parseCSV(b)
	if e != nil {
		t.Fatal(e)
	}
	if len(rs) != 3 || rs[0].Sire == nil {
		t.Fatal("missing parent")
	}
	for _, r := range rs {
		if e = validateRecord(r); e != nil {
			t.Fatal(e)
		}
	}
}
func TestAPIConnector(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/offspring" || r.URL.Query().Get("name") != "Milo" || r.Header.Get("Authorization") != "Bearer test" {
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode([]Record{{Ref: Ref{ID: "child", Name: "Juniper"}}})
	}))
	defer server.Close()
	data, e := newConnector(server.URL+"?private_token=secret", "test").fetch(context.Background(), Dog{Name: "Milo"}, true)
	if e != nil || len(data) != 1 || data[0].Record.ID != "child" {
		t.Fatalf("fetch %v %v", data, e)
	}
	if got := data[0].LookupURL; got != server.URL+"/offspring?dob=&name=Milo" {
		t.Fatalf("unexpected public lookup URL: %s", got)
	}
}
func TestHTTPAuthAndCSRF(t *testing.T) {
	auth, err := newPasswordVerifier("longpassword")
	if err != nil {
		t.Fatal(err)
	}
	h := App{User: "admin", Auth: auth}.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, tc := range []struct {
		name, user, password string
		csrf                 bool
		want                 int
	}{
		{"missing credentials", "", "", false, 401},
		{"wrong username", "other", "longpassword", true, 401},
		{"wrong password", "admin", "wrongpassword", true, 401},
		{"short password", "admin", "long", true, 401},
		{"no CSRF header", "admin", "longpassword", false, 403},
		{"valid", "admin", "longpassword", true, 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/roots", strings.NewReader("{}"))
			if tc.user != "" {
				r.SetBasicAuth(tc.user, tc.password)
			}
			if tc.csrf {
				r.Header.Set("X-Boxer-Request", "1")
				r.Header.Set("Content-Type", "application/json")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d", w.Code, tc.want)
			}
		})
	}
}
func testDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL for PostgreSQL integration tests")
	}
	admin, e := sql.Open("postgres", dsn)
	if e != nil {
		t.Fatal(e)
	}
	schemaName := fmt.Sprintf("boxer_test_%d", time.Now().UnixNano())
	if _, e = admin.Exec("CREATE SCHEMA " + schemaName); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA " + schemaName + " CASCADE"); admin.Close() })
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, e := url.Parse(dsn)
		if e != nil {
			t.Fatal(e)
		}
		q := u.Query()
		q.Set("search_path", schemaName)
		u.RawQuery = q.Encode()
		dsn = u.String()
	} else {
		dsn += " search_path=" + schemaName
	}
	db, e := sql.Open("postgres", dsn)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	if _, e = db.Exec(schema); e != nil {
		t.Fatal(e)
	}
	return db
}
func TestSelectiveIndexingIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	worker := Worker{DB: db}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	tx, e := db.BeginTx(ctx, nil)
	must(e)
	raw, e := os.ReadFile("examples/demo.json")
	must(e)
	var records []Record
	must(json.Unmarshal(raw, &records))
	records[0].URL = "https://example.invalid/dogs/milo"
	must(catalogueImport(ctx, tx, "demo", "demo.json", records))
	must(catalogueImport(ctx, tx, "demo", "another-export.json", records))
	must(catalogueImport(ctx, tx, "demo", "demo.json", records))
	f, e := os.Open("examples/second-source.csv")
	must(e)
	defer f.Close()
	second, e := parseCSV(f)
	must(e)
	must(catalogueImport(ctx, tx, "second", "second-source.csv", second))
	id, e := resolve(ctx, tx, "", records[0].Ref, 0)
	must(e)
	root := Root{DogID: id, Ancestors: true, AncestorLimit: 1, OffspringLimit: 1, Enabled: true, RefreshHours: 168}
	must(putRoot(ctx, tx, root))
	must(tx.Commit())
	drain := func() {
		t.Helper()
		must(worker.schedule(ctx))
		for i := 0; i < 30; i++ {
			j, e := worker.claim(ctx)
			if errors.Is(e, sql.ErrNoRows) {
				return
			}
			must(e)
			must(worker.process(ctx, j))
		}
		t.Fatal("job traversal did not finish")
	}
	count := func(want int) {
		t.Helper()
		var n int
		must(db.QueryRow("SELECT count(*) FROM dogs").Scan(&n))
		if n != want {
			t.Fatalf("canonical dogs=%d, want %d", n, want)
		}
	}
	drain()
	count(3)
	var observations int
	must(db.QueryRow("SELECT count(*) FROM observations WHERE dog_id=$1", id).Scan(&observations))
	if observations != 2 {
		t.Fatalf("source observations=%d want 2", observations)
	}
	d, e := dogByID(ctx, db, id)
	must(e)
	if d.SireID == nil || d.DamID == nil {
		t.Fatal("parents not linked")
	}
	locations, e := dogSourceLocations(ctx, db, id)
	must(e)
	for _, expected := range []SourceLocation{
		{Source: "demo", SourceID: "demo-1", Kind: "file", Relation: "record", Location: "demo.json"},
		{Source: "demo", SourceID: "demo-1", Kind: "file", Relation: "record", Location: "another-export.json"},
		{Source: "demo", SourceID: "demo-1", Kind: "url", Relation: "record", Location: records[0].URL},
	} {
		if !containsLocation(locations, expected) {
			t.Fatalf("missing root location %+v in %+v", expected, locations)
		}
	}
	parentLocations, e := dogSourceLocations(ctx, db, *d.SireID)
	must(e)
	if !containsLocation(parentLocations, SourceLocation{Source: "demo", SourceID: "demo-1", Kind: "url", Relation: "sire", Location: records[0].URL}) {
		t.Fatalf("missing parent reference evidence: %+v", parentLocations)
	}
	tx, e = db.BeginTx(ctx, nil)
	must(e)
	root.AncestorLimit = 0
	must(putRoot(ctx, tx, root))
	must(tx.Commit())
	drain()
	count(4)
	tx, e = db.BeginTx(ctx, nil)
	must(e)
	root.Offspring = true
	must(putRoot(ctx, tx, root))
	must(tx.Commit())
	drain()
	count(5)
	var childID int64
	must(db.QueryRow("SELECT id FROM dogs WHERE norm=$1", normalize(records[4].Name)).Scan(&childID))
	childLocations, e := dogSourceLocations(ctx, db, childID)
	must(e)
	if !containsLocation(childLocations, SourceLocation{Source: "demo", SourceID: "demo-5", Kind: "file", Relation: "record", Location: "demo.json"}) {
		t.Fatalf("missing offspring provenance: %+v", childLocations)
	}
	tx, e = db.BeginTx(ctx, nil)
	must(e)
	root.OffspringAncestors = true
	must(putRoot(ctx, tx, root))
	must(tx.Commit())
	drain()
	count(6)
	var unrelated int
	must(db.QueryRow("SELECT count(*) FROM dogs WHERE norm=$1", normalize(records[6].Name)).Scan(&unrelated))
	if unrelated != 0 {
		t.Fatal("unrelated dog was imported")
	}
	// Repeated runs must not create duplicates.
	tx, e = db.BeginTx(ctx, nil)
	must(e)
	must(startRun(ctx, tx, id))
	must(tx.Commit())
	drain()
	count(6)
	// Conflicting registry identity must not overwrite data.
	tx, e = db.BeginTx(ctx, nil)
	must(e)
	_, e = resolve(ctx, tx, "", Ref{Name: "Different", Registry: "DEMO", Registration: "001", DOB: "2001-01-01"}, 0)
	if !errors.Is(e, errConflict) {
		t.Fatalf("expected identity conflict, got %v", e)
	}
	must(tx.Rollback())
	// Prevent a parent cycle.
	tx, e = db.BeginTx(ctx, nil)
	must(e)
	e = setParent(ctx, tx, *d.SireID, id, "sire", "test", "cycle", nil)
	if !errors.Is(e, errConflict) {
		t.Fatalf("expected rejected cycle, got %v", e)
	}
	must(tx.Commit())
}
