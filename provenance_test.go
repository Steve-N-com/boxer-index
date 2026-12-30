package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func containsLocation(locations []SourceLocation, expected SourceLocation) bool {
	for _, loc := range locations {
		if loc == expected {
			return true
		}
	}
	return false
}

func TestSourceLocationValidation(t *testing.T) {
	for _, raw := range []string{"javascript:alert(1)", "data:text/html,test", "//example.org/dog", "https://user:password@example.org/dog", "https://example.org/\n", `https:\example.org`, "https:///dog", "file:///tmp/dog.json"} {
		if got := safeSourceURL(raw); got != "" {
			t.Errorf("unsafe source URL accepted: %q", got)
		}
	}
	for _, raw := range []string{"https://example.org/dog?id=1&name=Milo", "http://example.org/dog"} {
		if got := safeSourceURL(raw); got != raw {
			t.Errorf("valid URL changed: %q", got)
		}
	}
	for _, name := range []string{"/tmp/pedigree.csv", `C:\Users\Steve\pedigree.csv`, "pedigree.csv"} {
		if got, err := sourceFilename(name); err != nil || got != "pedigree.csv" {
			t.Fatalf("filename %q: %q %v", name, got, err)
		}
	}
	for _, name := range []string{"..", "bad\x00name", strings.Repeat("a", 256)} {
		if _, err := sourceFilename(name); err == nil {
			t.Errorf("invalid filename accepted: %q", name)
		}
	}
}

func TestSourceLocationsIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	rec := Record{Ref: Ref{ID: "online-1", Name: "Milo", DOB: "2020-01-01"}, URL: "https://example.org/dog/1"}
	tx, err := db.BeginTx(ctx, nil)
	must(err)
	id, err := storeRecord(ctx, tx, "api", rec, 0)
	must(err)
	must(tx.Commit())
	// Simulate data from the old version and confirm the startup schema is idempotent.
	_, err = db.Exec(schema)
	must(err)
	_, err = db.Exec(schema)
	must(err)
	old, err := dogSourceLocations(ctx, db, id)
	must(err)
	if len(old) != 1 || old[0].Location != rec.URL {
		t.Fatalf("legacy URL migration failed: %+v", old)
	}
	// Refresh the same record; retain the old online evidence and add the actual lookup.
	rec.URL = ""
	s := Sourced{Source: "api", Record: rec, LookupURL: "https://example.org/search?name=Milo"}
	tx, err = db.BeginTx(ctx, nil)
	must(err)
	_, err = storeRecord(ctx, tx, s.Source, s.Record, id)
	must(err)
	must(saveSourceLocations(ctx, tx, id, s, "record"))
	must(saveSourceLocations(ctx, tx, id, s, "record"))
	must(tx.Commit())
	// Verify the import handler captures the filename, then index a matching record.
	payload := `{"source":"local","filename":"C:\\exports\\dogs.json","format":"json","data":"[{\"id\":\"local-1\",\"name\":\"Milo\",\"dob\":\"2020-01-01\"}]"}`
	a := App{DB: db}
	r := httptest.NewRequest("POST", "/api/import", strings.NewReader(payload))
	w := httptest.NewRecorder()
	a.importFile(w, r)
	if w.Code != 200 {
		t.Fatalf("file import: %d %s", w.Code, w.Body.String())
	}
	d, err := dogByID(ctx, db, id)
	must(err)
	local, err := catalogueFind(ctx, db, d, false)
	must(err)
	if len(local) != 1 || len(local[0].Filenames) != 1 || local[0].Filenames[0] != "dogs.json" {
		t.Fatalf("filename not retained: %+v", local)
	}
	tx, err = db.BeginTx(ctx, nil)
	must(err)
	_, err = storeRecord(ctx, tx, local[0].Source, local[0].Record, id)
	must(err)
	must(saveSourceLocations(ctx, tx, id, local[0], "record"))
	must(tx.Commit())
	r = httptest.NewRequest("GET", "/api/dogs/1", nil)
	r.SetPathValue("id", strconv.FormatInt(id, 10))
	w = httptest.NewRecorder()
	a.detail(w, r)
	if w.Code != 200 {
		t.Fatalf("detail: %d %s", w.Code, w.Body.String())
	}
	var result struct {
		Locations []SourceLocation `json:"source_locations"`
	}
	must(json.Unmarshal(w.Body.Bytes(), &result))
	if len(result.Locations) != 3 {
		t.Fatalf("expected three distinct locations, got %+v", result.Locations)
	}
	for _, expected := range []SourceLocation{
		{Source: "api", SourceID: rec.ID, Kind: "url", Relation: "record", Location: "https://example.org/dog/1"},
		{Source: "api", SourceID: rec.ID, Kind: "lookup", Relation: "record", Location: s.LookupURL},
		{Source: "local", SourceID: "local-1", Kind: "file", Relation: "record", Location: "dogs.json"},
	} {
		if !containsLocation(result.Locations, expected) {
			t.Fatalf("missing %+v", expected)
		}
	}
}
