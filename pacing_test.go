package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestSourcePacingConfig(t *testing.T) {
	p, err := parseSourcePacing("", "")
	if err != nil || p.Min != 10*time.Second || p.Max != 20*time.Second {
		t.Fatalf("defaults: %+v %v", p, err)
	}
	p, err = parseSourcePacing("20s", "45s")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		if delay := p.gap(); delay < p.Min || delay > p.Max {
			t.Fatalf("out of bounds: %s", delay)
		}
	}
	for _, v := range [][2]string{{"0s", "20s"}, {"20s", "10s"}, {"10s", "61s"}, {"bad", "20s"}} {
		if _, err = parseSourcePacing(v[0], v[1]); err == nil {
			t.Fatalf("accepted invalid settings %v", v)
		}
	}
}

func TestRetryAfterAndBackoff(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{{"90", 90 * time.Second}, {"7200", 2 * time.Hour}, {now.Add(3 * time.Hour).Format(http.TimeFormat), 3 * time.Hour}, {now.Add(-time.Hour).Format(http.TimeFormat), 0}, {"invalid", 0}, {"-1", 0}} {
		if got := retryAfter(tc.value, now); got != tc.want {
			t.Errorf("Retry-After %q: %s want %s", tc.value, got, tc.want)
		}
	}
	for _, tc := range []struct {
		previous, status int
		retry, want      time.Duration
	}{{0, 429, 0, time.Minute}, {1, 503, 0, 2 * time.Minute}, {6, 500, 0, 30 * time.Minute}, {0, 429, 2 * time.Hour, 2 * time.Hour}, {0, 403, 0, time.Hour}} {
		_, got := sourceBackoff(tc.previous, tc.status, tc.retry)
		if got != tc.want {
			t.Errorf("backoff %+v: %s", tc, got)
		}
	}
}

func TestConnectorPacesSearchAndOffspring(t *testing.T) {
	var mu sync.Mutex
	var starts, ends []time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "Boxer-Index (+https://github.com/Steve-N-com/boxer-index)" {
			t.Errorf("unexpected UA: %s", r.UserAgent())
		}
		mu.Lock()
		starts = append(starts, time.Now())
		mu.Unlock()
		time.Sleep(15 * time.Millisecond)
		mu.Lock()
		ends = append(ends, time.Now())
		mu.Unlock()
		w.Write([]byte("[]"))
	}))
	defer server.Close()
	c := newConnector(server.URL, "")
	c.Gate.Pacing = sourcePacing{40 * time.Millisecond, 40 * time.Millisecond}
	for _, offspring := range []bool{false, true, false} {
		if _, err := c.fetch(context.Background(), Dog{Name: "Milo"}, offspring); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(starts) != 3 {
		t.Fatalf("requests: %d", len(starts))
	}
	for i := 1; i < len(starts); i++ {
		if gap := starts[i].Sub(ends[i-1]); gap < 40*time.Millisecond {
			t.Errorf("gap too short: %s", gap)
		}
	}
}

func TestConnectorHonorsCooldown(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(429)
	}))
	defer server.Close()
	c := newConnector(server.URL, "")
	if _, err := c.fetch(context.Background(), Dog{Name: "one"}, false); err == nil {
		t.Fatal("expected 429")
	}
	var deferred *sourceDeferred
	if _, err := c.fetch(context.Background(), Dog{Name: "two"}, true); !errors.As(err, &deferred) || time.Until(deferred.Until) < 59*time.Minute {
		t.Fatalf("expected source-wide cooldown, got %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 1 {
		t.Fatalf("sent %d requests during cooldown", requests)
	}
}

func TestConnectorCancelledWaitAndDisabled(t *testing.T) {
	c := newConnector("", "")
	if _, err := c.fetch(context.Background(), Dog{}, false); err != nil {
		t.Fatal(err)
	}
	g := &sourceGate{Pacing: sourcePacing{time.Second, time.Second}}
	r, err := g.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err = g.finish(context.Background(), r, 0, 0); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err = g.acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled wait got %v", err)
	}
}

func TestSourceGateIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	g := &sourceGate{DB: db, Pacing: sourcePacing{20 * time.Millisecond, 20 * time.Millisecond}}
	other := &sourceGate{DB: db, Pacing: g.Pacing}
	r, err := g.acquire(ctx)
	must(err)
	var deferred *sourceDeferred
	if _, err = other.acquire(ctx); !errors.As(err, &deferred) {
		t.Fatalf("overlapping worker was not deferred: %v", err)
	}
	must(g.finish(ctx, r, 2*time.Hour, 1))
	// New connector/worker must see the stored cooldown, not start afresh.
	if _, err = other.acquire(ctx); !errors.As(err, &deferred) || time.Until(deferred.Until) < 119*time.Minute {
		t.Fatalf("persisted cooldown: %v", err)
	}
	// A queued job is untouched while online work is paused; local-only indexing still works.
	tx, err := db.BeginTx(ctx, nil)
	must(err)
	id, err := resolve(ctx, tx, "", Ref{Name: "Milo"}, 0)
	must(err)
	must(putRoot(ctx, tx, Root{DogID: id, Enabled: true, RefreshHours: 168}))
	must(startRun(ctx, tx, id))
	must(tx.Commit())
	online := Worker{DB: db, Connector: Connector{Base: "https://example.invalid", Gate: other}}
	if _, err = online.claim(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("job claimed in cooldown: %v", err)
	}
	local := Worker{DB: db}
	job, err := local.claim(ctx)
	must(err)
	if job.Attempts != 1 {
		t.Fatalf("unexpected attempts: %d", job.Attempts)
	}
	online.fail(ctx, job, deferred)
	var attempts int
	var state string
	var available time.Time
	must(db.QueryRowContext(ctx, "SELECT attempts,state,available_at FROM jobs WHERE id=$1", job.ID).Scan(&attempts, &state, &available))
	if attempts != 0 || state != "queued" || available.Before(deferred.Until.Add(-time.Second)) {
		t.Fatalf("deferred job: %d %s %s", attempts, state, available)
	}
	// Expire the stored cooldown as if time elapsed and verify recovery.
	_, err = db.ExecContext(ctx, "UPDATE source_request_gate SET next_request_at=now()-interval '1 second' WHERE id=1")
	must(err)
	r, err = other.acquire(ctx)
	must(err)
	if r.failures != 1 {
		t.Fatalf("lost failure count: %d", r.failures)
	}
	must(other.finish(ctx, r, 0, 0))
	time.Sleep(25 * time.Millisecond)
	r, err = g.acquire(ctx)
	must(err)
	if r.failures != 0 {
		t.Fatalf("successful request did not reset backoff: %d", r.failures)
	}
	must(g.finish(ctx, r, 0, 0))
}
