package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestAncestorFreshnessIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	one := Ref{ID: "one", Name: "Root One", Registry: "TEST", Registration: "1", DOB: "2020-01-01", Sex: "M"}
	two := Ref{ID: "two", Name: "Root Two", Registry: "TEST", Registration: "2", DOB: "2021-01-01", Sex: "F"}
	shared := Ref{ID: "shared", Name: "Shared Ancestor", Registry: "TEST", Registration: "3", DOB: "2015-01-01", Sex: "M"}
	older := Ref{ID: "older", Name: "Older Ancestor", Registry: "TEST", Registration: "4", DOB: "2010-01-01", Sex: "M"}
	records := map[string]Record{
		one.Name: {Ref: one, Sire: &shared},
		two.Name: {Ref: two, Sire: &shared},
		shared.Name: {Ref: shared, Sire: &older},
		older.Name: {Ref: older},
	}
	var mu sync.Mutex
	counts := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		mu.Lock()
		counts[name]++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if record, ok := records[name]; ok {
			_ = json.NewEncoder(w).Encode([]Record{record})
		} else {
			_ = json.NewEncoder(w).Encode([]Record{})
		}
	}))
	defer server.Close()
	worker := Worker{DB: db, Connector: newConnector(server.URL, "")}
	worker.Connector.Gate.Pacing = sourcePacing{time.Millisecond, time.Millisecond}
	wantRequests := func(name string, want int) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if got := counts[name]; got != want {
			t.Fatalf("%s requests: got %d, want %d", name, got, want)
		}
	}
	root := func(ref Ref, limit, hours int) int64 {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		must(err)
		defer tx.Rollback()
		id, err := resolve(ctx, tx, "", ref, 0)
		must(err)
		must(putRoot(ctx, tx, Root{DogID: id, Ancestors: true, AncestorLimit: limit, Enabled: true, RefreshHours: hours}))
		must(startRun(ctx, tx, id))
		must(tx.Commit())
		return id
	}
	drain := func() {
		t.Helper()
		for i := 0; i < 20; i++ {
			j, err := worker.claim(ctx)
			if errors.Is(err, sql.ErrNoRows) {
				return
			}
			must(err)
			must(worker.process(ctx, j))
		}
		t.Fatal("indexing did not finish")
	}
	dogID := func(name string) int64 {
		t.Helper()
		var id int64
		must(db.QueryRow("SELECT id FROM dogs WHERE name=$1", name).Scan(&id))
		return id
	}
	note := func(rootID, ancestorID int64, want string) {
		t.Helper()
		var got string
		must(db.QueryRow(`SELECT j.error FROM jobs j JOIN roots r ON r.dog_id=j.root_id AND r.run=j.run
			WHERE j.root_id=$1 AND j.dog_id=$2 AND j.direction='up' AND j.state='done'`, rootID, ancestorID).Scan(&got))
		if got != want {
			t.Fatalf("job result %q, want %q", got, want)
		}
	}
	// The first run only indexes one generation. A parent reference is
	// not itself a completed profile lookup.
	idOne := root(one, 1, 168)
	j, err := worker.claim(ctx)
	must(err)
	must(worker.process(ctx, j))
	sharedID := dogID(shared.Name)
	var cacheCount int
	must(db.QueryRow("SELECT count(*) FROM ancestor_index_cache WHERE dog_id=$1", sharedID).Scan(&cacheCount))
	if cacheCount != 0 {
		t.Fatal("parent stub unexpectedly cached")
	}
	drain()
	wantRequests(shared.Name, 1)
	wantRequests(older.Name, 0)
	var searchedParents bool
	must(db.QueryRow("SELECT parents_indexed_at IS NOT NULL FROM ancestor_index_cache WHERE dog_id=$1", sharedID).Scan(&searchedParents))
	if searchedParents {
		t.Fatal("generation boundary incorrectly marked as searched")
	}
	// An unlimited run must extend the previous generation boundary.
	idTwo := root(two, 0, 168)
	drain()
	wantRequests(shared.Name, 2)
	wantRequests(older.Name, 1)
	olderID := dogID(older.Name)
	var before time.Time
	must(db.QueryRow("SELECT indexed_at FROM ancestor_index_cache WHERE dog_id=$1", sharedID).Scan(&before))
	// Both roots share a canonical ancestor: the next run prunes the
	// entire fresh branch and still always fetches the selected root.
	root(one, 0, 168)
	drain()
	wantRequests(one.Name, 2)
	wantRequests(shared.Name, 2)
	wantRequests(older.Name, 1)
	note(idOne, sharedID, "Ancestor branch already indexed recently; skipped")
	var upstreamJobs int
	must(db.QueryRow(`SELECT count(*) FROM jobs j JOIN roots r ON r.dog_id=j.root_id AND r.run=j.run
		WHERE j.root_id=$1 AND j.dog_id=$2`, idOne, olderID).Scan(&upstreamJobs))
	if upstreamJobs != 0 {
		t.Fatal("fresh branch unnecessarily queued upstream work")
	}
	var after time.Time
	must(db.QueryRow("SELECT indexed_at FROM ancestor_index_cache WHERE dog_id=$1", sharedID).Scan(&after))
	if !before.Equal(after) {
		t.Fatal("skipping a lookup must not extend its freshness")
	}
	// A stale deeper ancestor still needs work. Follow saved links
	// without requesting the fresh intermediate profile again.
	_, err = db.Exec("UPDATE ancestor_index_cache SET indexed_at=now()-interval '25 hours',parents_indexed_at=now()-interval '25 hours' WHERE dog_id=$1", olderID)
	must(err)
	root(two, 0, 24)
	drain()
	wantRequests(two.Name, 2)
	wantRequests(shared.Name, 2)
	wantRequests(older.Name, 2)
	note(idTwo, sharedID, "Ancestor indexed recently; reused saved parent links")
	// New catalogue data invalidates existing coverage, even when the
	// previous ancestor lookup was successful and very recent.
	tx, err := db.BeginTx(ctx, nil)
	must(err)
	must(catalogueImport(ctx, tx, "new-catalogue", "dogs.json", []Record{{Ref: Ref{ID: "new", Name: "Unrelated Boxer"}}}))
	must(tx.Commit())
	root(one, 0, 168)
	drain()
	wantRequests(shared.Name, 3)
	wantRequests(older.Name, 3)
}
