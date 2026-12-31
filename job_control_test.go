package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestJobControlsIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	worker := Worker{DB: db}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Reproduce a pre-upgrade state constraint, then apply the schema again.
	_, err := db.Exec(`ALTER TABLE jobs DROP CONSTRAINT jobs_state_check;
		ALTER TABLE jobs ADD CONSTRAINT jobs_state_check CHECK(state IN ('queued','running','done','failed'))`)
	must(err)
	_, err = db.Exec(schema)
	must(err)

	_, err = db.Exec(`INSERT INTO dogs(name,norm) SELECT 'Boxer '||g, 'boxer'||g FROM generate_series(1,6) g;
		INSERT INTO roots(dog_id,run,next_run) VALUES(1,2,now()-interval '1 hour');
		INSERT INTO jobs(root_id,run,dog_id,direction,depth,state,lease_until)
			VALUES (1,2,1,'up',4,'queued',NULL),(1,2,2,'up',4,'queued',NULL),
			(1,2,3,'up',2,'running',now()+interval '30 minutes'),
			(1,2,4,'up',2,'done',NULL),(1,2,5,'up',2,'failed',NULL),
			(1,1,6,'up',2,'queued',NULL);
		UPDATE jobs SET attempts=2,available_at=now()+interval '1 hour',error='retry pending' WHERE id=1`)
	must(err)
	auth, err := newPasswordVerifier("longpassword")
	must(err)
	app := App{DB: db, User: "admin", Auth: auth}
	handler := app.routes()
	action := func(id int64, name string, status int) {
		t.Helper()
		r := httptest.NewRequest("POST", fmt.Sprintf("/api/jobs/%d/action", id), strings.NewReader(fmt.Sprintf(`{"action":%q}`, name)))
		r.SetBasicAuth("admin", "longpassword")
		r.Header.Set("X-Boxer-Request", "1")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("job %d %s: got HTTP %d want %d: %s", id, name, w.Code, status, w.Body.String())
		}
	}
	// The authenticated mutation path is protected by the same CSRF rule.
	r := httptest.NewRequest("POST", "/api/jobs/1/action", strings.NewReader(`{"action":"pause"}`))
	r.SetBasicAuth("admin", "longpassword")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w,r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("mutation without request header: %d", w.Code)
	}
	action(1, "invalid", http.StatusBadRequest)
	action(1, "pause", http.StatusOK)
	action(2, "cancel", http.StatusOK)
	action(2, "resume", http.StatusConflict)
	action(3, "pause", http.StatusConflict)
	action(3, "cancel", http.StatusConflict)
	action(4, "cancel", http.StatusConflict)
	action(5, "resume", http.StatusConflict)
	action(6, "pause", http.StatusNotFound)
	action(999, "cancel", http.StatusNotFound)

	// A paused retry keeps its attempts and original cooldown, including
	// when another pedigree path discovers it at a shallower depth.
	var cooldown time.Time
	must(db.QueryRow("SELECT available_at FROM jobs WHERE id=1").Scan(&cooldown))
	root, err := getRoot(ctx, db, 1)
	must(err)
	must(enqueue(ctx, db, root, 1, "up", 1))
	must(enqueue(ctx, db, root, 2, "up", 1))
	var state, note string
	var attempts, depth int
	var after time.Time
	must(db.QueryRow("SELECT state,attempts,depth,available_at,error FROM jobs WHERE id=1").Scan(&state,&attempts,&depth,&after,&note))
	if state!="paused" || attempts!=2 || depth!=1 || !after.Equal(cooldown) || note!="retry pending" {
		t.Fatalf("rediscovery changed paused retry: %s %d %d %v %q", state, attempts, depth, after, note)
	}
	must(db.QueryRow("SELECT state,depth FROM jobs WHERE id=2").Scan(&state,&depth))
	if state!="cancelled" || depth!=4 {
		t.Fatalf("rediscovery revived cancelled job: %s %d", state, depth)
	}
	// Simulate other active work finishing; an overdue automatic refresh
	// must not discard the paused task and replace its current run.
	_, err = db.Exec("UPDATE jobs SET state='done',lease_until=NULL WHERE id=3")
	must(err)
	must(worker.schedule(ctx))
	root, err = getRoot(ctx, db, 1)
	must(err)
	if root.Run != 2 {
		t.Fatal("automatic refresh superseded a paused job")
	}
	if _, err = worker.claim(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("claimed paused/cancelled task: %v", err)
	}

	// Counts and list data use the same current-run scope.
	statusResponse := httptest.NewRecorder()
	app.status(statusResponse, httptest.NewRequest("GET","/api/status",nil))
	var counts map[string]any
	must(json.Unmarshal(statusResponse.Body.Bytes(), &counts))
	if statusResponse.Code!=200 || counts["paused"]!=float64(1) || counts["cancelled"]!=float64(1) || counts["queued"]!=float64(0) {
		t.Fatalf("unexpected status: %s", statusResponse.Body.String())
	}
	page := readPage[Job](t, app.jobs, "/api/jobs?page=1&page_size=10")
	if page.Total!=5 || page.Items[0].State!="paused" || page.Items[0].RootName!="Boxer 1" {
		t.Fatalf("paused task not visible with root: %+v", page)
	}

	action(1, "resume", http.StatusOK)
	must(db.QueryRow("SELECT state,attempts,available_at FROM jobs WHERE id=1").Scan(&state,&attempts,&after))
	if state!="queued" || attempts!=2 || !after.Equal(cooldown) {
		t.Fatalf("resume lost retry state: %s %d %v",state,attempts,after)
	}
	if _, err = worker.claim(ctx); !errors.Is(err,sql.ErrNoRows) {
		t.Fatalf("resume bypassed cooldown: %v",err)
	}
	_, err = db.Exec("UPDATE jobs SET available_at=now() WHERE id=1")
	must(err)
	job, err := worker.claim(ctx)
	must(err)
	if job.ID!=1 || job.Attempts!=3 {
		t.Fatalf("wrong resumed job: %+v",job)
	}
	action(1,"cancel",http.StatusConflict)
	// Cancelling a paused task is also allowed.
	must(enqueue(ctx, db, root, 6, "up", 2))
	var heldID int64
	must(db.QueryRow("SELECT id FROM jobs WHERE root_id=1 AND run=2 AND dog_id=6").Scan(&heldID))
	action(heldID, "pause", http.StatusOK)
	action(heldID, "cancel", http.StatusOK)
	action(heldID, "resume", http.StatusConflict)
	// Explicit refresh creates a new run; user controls never delete dogs.
	tx, err := db.BeginTx(ctx,nil)
	must(err)
	must(startRun(ctx,tx,1))
	must(tx.Commit())
	action(1,"pause",http.StatusNotFound)
	var dogs int
	must(db.QueryRow("SELECT count(*) FROM dogs").Scan(&dogs))
	if dogs!=6 {
		t.Fatalf("dog records changed: %d",dogs)
	}
}

// A claimed task cannot be paused concurrently, and a successful pause
// cannot subsequently be claimed. Exercise both operations on one ready row.
func TestPauseClaimRaceIntegration(t *testing.T) {
	db:=testDB(t)
	ctx:=context.Background()
	_,err:=db.Exec(`INSERT INTO dogs(name,norm) VALUES('Boxer','boxer');
		INSERT INTO roots(dog_id,run) VALUES(1,1);
		INSERT INTO jobs(root_id,run,dog_id,direction,depth) VALUES(1,1,1,'up',0)`)
	if err!=nil{t.Fatal(err)}
	app:=App{DB:db}
	worker:=Worker{DB:db}
	start:=make(chan struct{})
	claimed:=make(chan error,1)
	go func(){
		<-start
		_,e:=worker.claim(ctx)
		claimed<-e
	}()
	r:=httptest.NewRequest("POST","/api/jobs/1/action",strings.NewReader(`{"action":"pause"}`))
	r.SetPathValue("id","1")
	w:=httptest.NewRecorder()
	close(start)
	app.jobAction(w,r)
	claimErr:=<-claimed
	var state string
	if err=db.QueryRow("SELECT state FROM jobs WHERE id=1").Scan(&state);err!=nil{t.Fatal(err)}
	switch w.Code{
	case http.StatusOK:
		if !errors.Is(claimErr,sql.ErrNoRows)||state!="paused"{t.Fatalf("paused task claimed: %v %s",claimErr,state)}
	case http.StatusConflict:
		if claimErr!=nil||state!="running"{t.Fatalf("claim did not win: %v %s",claimErr,state)}
	default:
		t.Fatalf("unexpected response %d: %s",w.Code,w.Body.String())
	}
}
