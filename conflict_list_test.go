package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func TestConflictListFiltersIntegration(t *testing.T) {
	db := testDB(t)
	app := App{DB: db}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := db.Exec(`INSERT INTO dogs(name,norm) VALUES
		('Over The Moon Con Tilia','overthemooncontilia'),
		('Other Boxer','otherboxer'),('No Conflicts','noconflicts');
		INSERT INTO conflicts(dog_id,source,source_id,reason,payload,created_at,resolved) VALUES
		(1,'demo','old','pedigree cycle','{}',now()-interval '2 days',false),
		(1,'demo','recent','unverified offspring relationship','{}',now()-interval '1 day',false),
		(1,'demo','resolved','invalid parent relationship','{}',now(),true),
		(3,'demo','resolved-only','pedigree cycle','{}',now(),true),
		(NULL,'demo','unknown','pedigree cycle','{}',now(),false);
		INSERT INTO conflicts(dog_id,source,source_id,reason,payload)
		SELECT 2,'demo','bulk-'||g,'unverified offspring relationship','{}'
		FROM generate_series(1,205) g`)
	must(err)

	get := func(query string) conflictPage {
		t.Helper()
		w := httptest.NewRecorder()
		app.conflicts(w, httptest.NewRequest("GET", "/api/conflicts?"+query, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var result conflictPage
		must(json.Unmarshal(w.Body.Bytes(), &result))
		return result
	}
	name := url.QueryEscape("OVER-the Moon")
	r := get("q="+name+"&page=1&page_size=1")
	if r.Total != 2 || r.TotalPages != 2 || len(r.Items) != 1 || r.Items[0].SourceID != "recent" {
		t.Fatalf("name filter or ordering incorrect: %+v", r)
	}
	r = get("q="+name+"&page=2&page_size=1")
	if len(r.Items) != 1 || r.Items[0].SourceID != "old" {
		t.Fatalf("older conflict missing: %+v", r)
	}
	r = get("q="+name+"&type=pedigree+cycle&page=999&page_size=25")
	if r.Total != 1 || r.Page != 1 || len(r.Items) != 1 || r.Items[0].SourceID != "old" {
		t.Fatalf("combined filters or page clamp incorrect: %+v", r)
	}
	if len(r.Types) != 2 || r.Types[0] != "pedigree cycle" || r.Types[1] != "unverified offspring relationship" {
		t.Fatalf("global unresolved types incorrect: %v", r.Types)
	}
	r = get("type=pedigree+cycle&page=1&page_size=25")
	if r.Total != 2 || len(r.Items) != 2 || r.Items[0].DogID != 0 {
		t.Fatalf("type filter excluded unlinked conflict: %+v", r)
	}
	r = get("q="+name+"&type=invalid+parent+relationship&page=1")
	if r.Total != 0 || len(r.Items) != 0 {
		t.Fatalf("resolved conflicts were included: %+v", r)
	}
	r = get("q=Other+Boxer&page=9&page_size=25")
	if r.Total != 205 || r.Page != 9 || len(r.Items) != 5 {
		t.Fatalf("pagination beyond old cap incorrect: %+v", r)
	}

	// API callers without pagination parameters retain the legacy array.
	w := httptest.NewRecorder()
	app.conflicts(w, httptest.NewRequest("GET", "/api/conflicts?q="+name, nil))
	var legacy []reviewItem
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &legacy) != nil || len(legacy) != 2 {
		t.Fatalf("legacy filtered response: %d %s", w.Code, w.Body.String())
	}
	for id, want := range map[int]int64{1: 2, 2: 205, 3: 0} {
		w := httptest.NewRecorder()
		s := strconv.Itoa(id)
		req := httptest.NewRequest("GET", "/api/dogs/"+s, nil)
		req.SetPathValue("id", s)
		app.detail(w, req)
		var d struct { PendingConflicts int64 `json:"pending_conflicts"` }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &d) != nil || d.PendingConflicts != want {
			t.Fatalf("dog %d pending count: %d %s", id, w.Code, w.Body.String())
		}
	}
}
