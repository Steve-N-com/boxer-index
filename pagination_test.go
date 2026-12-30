package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParsePage(t *testing.T) {
	for _, path := range []string{
		"?page=0", "?page=-1", "?page=bad", "?page=9223372036854775808",
		"?page_size=0", "?page_size=201", "?page_size=-10", "?page_size=abc",
		"?page=", "?page_size=",
	} {
		if _, err := parsePage(httptest.NewRequest("GET", "/api/dogs"+path, nil), 200); err == nil {
			t.Errorf("accepted invalid request %s", path)
		}
	}
	p, err := parsePage(httptest.NewRequest("GET", "/api/dogs?page=2", nil), 200)
	if err != nil || p.page != 2 || p.size != 50 || p.legacy {
		t.Fatalf("unexpected defaults: %+v %v", p, err)
	}
	p, err = parsePage(httptest.NewRequest("GET", "/api/jobs", nil), 300)
	if err != nil || !p.legacy || p.size != 300 {
		t.Fatalf("legacy request: %+v %v", p, err)
	}
	result := newPage[Dog](pageRequest{page: 9223372036854775807, size: 50}, 357)
	if result.Page != 8 || result.TotalPages != 8 || result.offset() != 350 {
		t.Fatalf("large page should clamp safely: %+v", result)
	}
}

func readPage[T any](t *testing.T, handler http.HandlerFunc, path string) pageResult[T] {
	t.Helper()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("%s status %d: %s", path, w.Code, w.Body.String())
	}
	var result pageResult[T]
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestPaginatedListsIntegration(t *testing.T) {
	db := testDB(t)
	app := App{DB: db}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// More than the previous limits, including dogs with identical names
	// and jobs with identical update times to exercise deterministic ties.
	_, err := db.Exec(`INSERT INTO dogs(name,norm)
		SELECT 'Boxer '||lpad((g/3)::text,3,'0'), 'boxer'||lpad((g/3)::text,3,'0')
		FROM generate_series(1,357) g`)
	must(err)
	_, err = db.Exec(`INSERT INTO registrations(registry,number,dog_id)
		VALUES ('demo','testregistry123',357)`)
	must(err)
	_, err = db.Exec(`INSERT INTO roots(dog_id,run) VALUES(1,2)`)
	must(err)
	_, err = db.Exec(`INSERT INTO jobs(root_id,run,dog_id,direction,depth,state)
		SELECT 1,2,id,'up',1,CASE id%4 WHEN 0 THEN 'running' WHEN 1 THEN 'queued' WHEN 2 THEN 'failed' ELSE 'done' END FROM dogs;
		INSERT INTO jobs(root_id,run,dog_id,direction,depth,state)
		SELECT 1,1,id,'up',1,'done' FROM dogs WHERE id<=10`)
	must(err)

	seen := map[int64]bool{}
	var prev Dog
	for page := 1; page <= 8; page++ {
		p := readPage[Dog](t, app.dogs, fmt.Sprintf("/api/dogs?page=%d&page_size=50", page))
		if p.Page != int64(page) || p.Total != 357 || p.TotalPages != 8 || p.PageSize != 50 {
			t.Fatalf("wrong dog page metadata: %+v", p)
		}
		want := 50
		if page == 8 {
			want = 7
		}
		if len(p.Items) != want {
			t.Fatalf("dog page %d has %d items, want %d", page, len(p.Items), want)
		}
		for _, d := range p.Items {
			if seen[d.ID] || d.Name < prev.Name || (d.Name == prev.Name && d.ID <= prev.ID) {
				t.Fatalf("duplicate or misordered dog: %+v", d)
			}
			seen[d.ID] = true
			prev = d
		}
	}
	if len(seen) != 357 {
		t.Fatal("not all dogs were visible")
	}
	p := readPage[Dog](t, app.dogs, "/api/dogs?page=2&page_size=2&q=Boxer+001")
	if p.Total != 3 || p.TotalPages != 2 || len(p.Items) != 1 || p.Items[0].Name != "Boxer 001" {
		t.Fatalf("incorrect paginated search: %+v", p)
	}
	p = readPage[Dog](t, app.dogs, "/api/dogs?page=99&page_size=50&q=TestRegistry-123")
	if p.Total != 1 || p.Page != 1 || len(p.Items) != 1 || p.Items[0].ID != 357 {
		t.Fatalf("registration search or clamp failed: %+v", p)
	}
	p = readPage[Dog](t, app.dogs, "/api/dogs?page=99&q=notfound")
	if p.Total != 0 || p.Page != 1 || p.TotalPages != 1 || p.Items == nil || len(p.Items) != 0 {
		t.Fatalf("empty page incorrect: %+v", p)
	}

	seen = map[int64]bool{}
	priority := map[string]int{"running": 0, "queued": 1, "failed": 2, "done": 3}
	lastPriority := -1
	var lastID int64
	for page := 1; page <= 8; page++ {
		p := readPage[Job](t, app.jobs, fmt.Sprintf("/api/jobs?page=%d&page_size=50", page))
		if p.Total != 357 || p.Page != int64(page) || p.TotalPages != 8 {
			t.Fatalf("wrong queue metadata: %+v", p)
		}
		for _, j := range p.Items {
			pri := priority[j.State]
			if j.Run != 2 || seen[j.ID] || pri < lastPriority || (pri == lastPriority && j.ID >= lastID) {
				t.Fatalf("duplicate, stale or misordered job: %+v", j)
			}
			seen[j.ID] = true
			lastPriority, lastID = pri, j.ID
		}
	}
	if len(seen) != 357 {
		t.Fatal("not all jobs were visible")
	}
	// A new indexing run supersedes every old job; refreshing a late page
	// should return an empty first page, not leave the UI stranded.
	_, err = db.Exec("UPDATE roots SET run=3 WHERE dog_id=1")
	must(err)
	q := readPage[Job](t, app.jobs, "/api/jobs?page=8&page_size=50")
	if q.Page != 1 || q.Total != 0 || len(q.Items) != 0 || q.Items == nil {
		t.Fatalf("queue did not clamp after refresh: %+v", q)
	}

	// Existing clients calling the old endpoint without page parameters
	// still receive the original array shape.
	w := httptest.NewRecorder()
	app.dogs(w, httptest.NewRequest("GET", "/api/dogs", nil))
	var legacy []Dog
	must(json.Unmarshal(w.Body.Bytes(), &legacy))
	if w.Code != http.StatusOK || len(legacy) != 200 {
		t.Fatalf("legacy dog response changed: status %d, rows %d", w.Code, len(legacy))
	}
}
