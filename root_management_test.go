package main

import (
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "net/http"
 "net/http/httptest"
 "strings"
 "sync"
 "testing"
 "time"
)

func TestRemoveIndexingRootPreservesDogsIntegration(t *testing.T) {
 db := testDB(t)
 ctx := context.Background()
 must := func(e error) { t.Helper(); if e != nil { t.Fatal(e) } }
 _,e := db.Exec(`INSERT INTO dogs(name,norm,sex) VALUES('Root','root','M'),('Child','child','F'),('Other','other','M');
 UPDATE dogs SET sire_id=1 WHERE id=2;
 INSERT INTO roots(dog_id,run) VALUES(1,1),(3,1);
 INSERT INTO jobs(root_id,run,dog_id,direction,depth,state,attempts,lease_until)
 VALUES (1,1,1,'up',0,'running',1,now()+interval '30 minutes'),(1,1,2,'up',1,'queued',0,NULL),(3,1,1,'up',1,'queued',0,NULL);
 INSERT INTO manual_queries(root_id,dog_id,job_id,run,depth,direction,source,reason,links)
 VALUES (1,1,1,1,0,'up','afboxer','blocked','[]'),(3,1,3,1,1,'up','afboxer','blocked','[]');
 INSERT INTO registrations(registry,number,dog_id) VALUES('lof','123456',1);
 INSERT INTO observations(source,source_id,dog_id,payload) VALUES('test','parent',1,'{"name":"Root"}');
 INSERT INTO source_locations(dog_id,source,source_id,kind,relation,location) VALUES(1,'test','parent','file','record','dogs.json');
 INSERT INTO registry_seeds(dog_id,source,source_id) VALUES(1,'afboxer','profile');
 INSERT INTO conflicts(dog_id,source,source_id,reason,payload) VALUES(1,'test','parent','conflicting name','{}');
 INSERT INTO ancestor_index_cache(dog_id,source_scope,indexed_at) VALUES(1,'scope',now());`)
 must(e)
 auth,e:=newPasswordVerifier("longpassword");must(e)
 handler:=App{DB:db,User:"admin",Auth:auth}.routes()
 remove:=func(id string,protect bool,want int) {
  t.Helper()
  r:=httptest.NewRequest("POST","/api/roots/"+id+"/remove",strings.NewReader("{}"))
  r.SetBasicAuth("admin","longpassword")
  if protect {r.Header.Set("X-Boxer-Request","1");r.Header.Set("Content-Type","application/json")}
  w:=httptest.NewRecorder();handler.ServeHTTP(w,r)
  if w.Code!=want{t.Fatalf("HTTP %d want %d: %s",w.Code,want,w.Body.String())}
 }
 remove("1",false,403)
 remove("0",true,400)
 remove("1",true,200)
 remove("1",true,404)
 count:=func(want int,query string){t.Helper();var n int;must(db.QueryRow(query).Scan(&n));if n!=want{t.Fatalf("%s = %d, want %d",query,n,want)}}
 count(3,"SELECT count(*) FROM dogs")
 count(1,"SELECT count(*) FROM dogs WHERE id=2 AND sire_id=1")
 for _,table:=range []string{"registrations","observations","source_locations","registry_seeds","conflicts","ancestor_index_cache"}{
  count(1,"SELECT count(*) FROM "+table+" WHERE dog_id=1")
 }
 count(0,"SELECT count(*) FROM roots WHERE dog_id=1")
 count(0,"SELECT count(*) FROM jobs WHERE root_id=1")
 count(0,"SELECT count(*) FROM manual_queries WHERE root_id=1")
 count(1,"SELECT count(*) FROM roots WHERE dog_id=3")
 count(1,"SELECT count(*) FROM jobs WHERE root_id=3 AND dog_id=1")
 count(1,"SELECT count(*) FROM manual_queries WHERE root_id=3 AND dog_id=1")
 // A worker holding an old claim exits harmlessly after the root disappears.
 worker:=Worker{DB:db}
 must(worker.process(ctx,Job{ID:1,RootID:1,Run:1,DogID:1,Direction:"up",Attempts:1}))
 // Recreating the root does not revive its deleted jobs.
 tx,e:=db.BeginTx(ctx,nil);must(e)
 must(putRoot(ctx,tx,Root{DogID:1,Ancestors:true,Enabled:true,RefreshHours:168}))
 must(startRun(ctx,tx,1));must(tx.Commit())
 count(1,"SELECT count(*) FROM jobs WHERE root_id=1")
 count(0,"SELECT count(*) FROM jobs WHERE id IN (1,2)")
}

func TestMissingAncestorsOnlyIntegration(t *testing.T) {
 db:=testDB(t)
 ctx:=context.Background()
 must:=func(e error){t.Helper();if e!=nil{t.Fatal(e)}}
 // Root and its father have both parents. Its mother has one parent, and
 // has a recent successful lookup in the cache. A complete grandparent at
 // the boundary has additional known parents outside the requested depth.
 _,e:=db.Exec(`INSERT INTO dogs(name,norm,sex) VALUES
 ('Root','root','M'),('Father','father','M'),('Mother','mother','F'),
 ('Grandfather','grandfather','M'),('Grandmother','grandmother','F'),
 ('Maternal grandfather','maternalgrandfather','M'),
 ('Older father','olderfather','M'),('Older mother','oldermother','F');
 UPDATE dogs SET sire_id=2,dam_id=3 WHERE id=1;
 UPDATE dogs SET sire_id=4,dam_id=5 WHERE id=2;
 UPDATE dogs SET sire_id=6 WHERE id=3;
 UPDATE dogs SET sire_id=7,dam_id=8 WHERE id=4;
 INSERT INTO registrations(registry,number,dog_id) VALUES('demo','3',3);`)
 must(e)
 var mu sync.Mutex
 calls:=map[string]int{}
 server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  name:=r.URL.Query().Get("name")
  mu.Lock();calls[name]++;mu.Unlock()
  w.Header().Set("Content-Type","application/json")
  if name=="Mother" {
   _=json.NewEncoder(w).Encode([]Record{{Ref:Ref{ID:"mother",Name:"Mother",Registry:"DEMO",Registration:"3",Sex:"F"},Dam:&Ref{ID:"new-dam",Name:"Missing grandmother",Sex:"F"}}})
  }else{_=json.NewEncoder(w).Encode([]Record{})}
 }))
 defer server.Close()
 worker:=Worker{DB:db,Connector:newConnector(server.URL,"")}
 worker.Connector.Gate.Pacing=sourcePacing{time.Millisecond,time.Millisecond}
 scope,e:=worker.ancestorSourceScope(ctx,db);must(e)
 must(rememberAncestorSearch(ctx,db,3,scope,true))
 tx,e:=db.BeginTx(ctx,nil);must(e)
 root:=Root{DogID:1,Ancestors:true,AncestorLimit:2,MissingAncestorsOnly:true,Enabled:true,RefreshHours:168}
 must(putRoot(ctx,tx,root));must(startRun(ctx,tx,1));must(tx.Commit())
 got,e:=getRoot(ctx,db,1);must(e)
 if !got.MissingAncestorsOnly||got.AncestorLimit!=2{t.Fatalf("root setting not saved: %+v",got)}
 for i:=0;i<20;i++{
  j,e:=worker.claim(ctx)
  if errors.Is(e,sql.ErrNoRows){break}
  must(e);must(worker.process(ctx,j))
  if i==19{t.Fatal("indexing did not finish")}
 }
 mu.Lock()
 for _,name:=range []string{"Root","Father","Grandfather","Older father","Older mother"}{if calls[name]!=0{t.Errorf("%s unexpectedly looked up %d times",name,calls[name])}}
 for _,name:=range []string{"Mother","Grandmother","Maternal grandfather","Missing grandmother"}{if calls[name]!=1{t.Errorf("%s looked up %d times, want 1",name,calls[name])}}
 mu.Unlock()
 var damID int64
 must(db.QueryRow("SELECT dam_id FROM dogs WHERE id=3").Scan(&damID))
 var depth int
 must(db.QueryRow("SELECT depth FROM jobs WHERE root_id=1 AND dog_id=$1",damID).Scan(&depth))
 if depth!=2{t.Fatalf("missing grandparent depth %d",depth)}
 var n int
 must(db.QueryRow("SELECT count(*) FROM jobs WHERE root_id=1 AND depth>2").Scan(&n))
 if n!=0{t.Fatal("generation limit exceeded")}
 must(db.QueryRow("SELECT count(*) FROM jobs WHERE root_id=1 AND state='done' AND error LIKE 'Both parents already known%'").Scan(&n))
 if n!=3{t.Fatalf("expected 3 known-parent skips, got %d",n)}
 // Existing settings default off and the option can also be disabled again.
 tx,e=db.BeginTx(ctx,nil);must(e)
 root.MissingAncestorsOnly=false;must(putRoot(ctx,tx,root));must(tx.Commit())
 got,e=getRoot(ctx,db,1);must(e)
 if got.MissingAncestorsOnly{t.Fatal("missing-only setting did not clear")}
}

// An outbound lookup may be in flight when the user removes the root. The
// worker must recognize deletion under the same advisory lock before storing
// any of the returned profile, parents or new queue work.
func TestRemoveRootDuringLookupIntegration(t *testing.T) {
 db:=testDB(t)
 ctx:=context.Background()
 _,e:=db.Exec(`INSERT INTO dogs(name,norm) VALUES('Root','root');
 INSERT INTO roots(dog_id,run) VALUES(1,1);
 INSERT INTO jobs(root_id,run,dog_id,direction,depth) VALUES(1,1,1,'up',0);`)
 if e!=nil{t.Fatal(e)}
 server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  req:=httptest.NewRequest("POST","/api/roots/1/remove",strings.NewReader("{}"))
  req.SetPathValue("id","1")
  result:=httptest.NewRecorder()
  App{DB:db}.removeRoot(result,req)
  if result.Code!=200{http.Error(w,result.Body.String(),500);return}
  w.Header().Set("Content-Type","application/json")
  _=json.NewEncoder(w).Encode([]Record{{Ref:Ref{ID:"root",Name:"Root",DOB:"2020-01-01",Sex:"M"},Sire:&Ref{Name:"Should not be imported",Sex:"M"}}})
 }))
 defer server.Close()
 worker:=Worker{DB:db,Connector:newConnector(server.URL,"")}
 worker.Connector.Gate.Pacing=sourcePacing{time.Millisecond,time.Millisecond}
 j,e:=worker.claim(ctx);if e!=nil{t.Fatal(e)}
 if e=worker.process(ctx,j);e!=nil{t.Fatal(e)}
 d,e:=dogByID(ctx,db,1);if e!=nil{t.Fatal(e)}
 if d.DOB!=""||d.SireID!=nil||d.Sex!=""{t.Fatalf("removed root received late data: %+v",d)}
 for _,query:=range []string{"SELECT count(*) FROM roots","SELECT count(*) FROM jobs","SELECT count(*) FROM observations","SELECT count(*) FROM dogs WHERE id<>1"}{
  var n int
  if e=db.QueryRow(query).Scan(&n);e!=nil||n!=0{t.Fatalf("%s = %d, err=%v",query,n,e)}
 }
}
