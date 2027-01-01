package main

import (
 "context"
 "encoding/json"
 "net/http/httptest"
 "strings"
 "strconv"
 "testing"
)

func TestConflictReviewIntegration(t *testing.T){
 db:=testDB(t);ctx:=context.Background()
 tx,e:=db.BeginTx(ctx,nil);if e!=nil{t.Fatal(e)}
 must:=func(e error){t.Helper();if e!=nil{t.Fatal(e)}}
 a:=Record{Ref:Ref{ID:"first",Name:"Example Boxer",Registry:"DEMO",Registration:"123",DOB:"2020-01-01",Sex:"M"},Colour:"Fawn",URL:"https://example.invalid/first",Sire:&Ref{ID:"father-one",Name:"First Sire",Registry:"DEMO",Registration:"456",DOB:"2017-01-01",Sex:"M"}}
 b:=Record{Ref:Ref{ID:"second",Name:"Example Boxer",Registry:"DEMO",Registration:"123",DOB:"2020-01-01",Sex:"M"},Colour:"Brindle",URL:"https://example.invalid/second",Sire:&Ref{ID:"father-two",Name:"Second Sire",Registry:"DEMO",Registration:"789",DOB:"2016-01-01",Sex:"M"}}
 must(catalogueImport(ctx,tx,"first","first.json",[]Record{a}))
 must(catalogueImport(ctx,tx,"second","second.json",[]Record{b}))
 dog,e:=storeRecord(ctx,tx,"first",a,0);must(e)
 _,e=addParent(ctx,tx,dog,a.Sire,"sire","first",a.ID);must(e)
 _,e=storeRecord(ctx,tx,"second",b,dog);must(e)
 _,e=addParent(ctx,tx,dog,b.Sire,"sire","second",b.ID);must(e)
 must(tx.Commit())
 get:=func(reason string)reviewItem{
  t.Helper()
  c,e:=scanReview(db.QueryRowContext(ctx,"SELECT "+reviewCols+" FROM conflicts WHERE dog_id=$1 AND reason=$2 AND NOT resolved",dog,reason));must(e)
  must(prepareReview(ctx,db,&c));return c
 }
 choose:=func(c reviewItem,token,choice string,want int){
  t.Helper()
  raw,_:=json.Marshal(map[string]string{"choice":choice,"token":token})
  req:=httptest.NewRequest("POST","/api/conflicts/1/resolve",strings.NewReader(string(raw)))
  req.SetPathValue("id",strconv.FormatInt(c.ID,10))
  w:=httptest.NewRecorder()
  App{DB:db}.resolveReview(w,req)
  if w.Code!=want{t.Fatalf("status=%d want %d: %s",w.Code,want,w.Body.String())}
 }
 c:=get("conflicting colour")
 if c.Current!="Fawn"||c.Incoming!="Brindle"||!c.CanAccept||len(c.CurrentSources)!=1||c.CurrentSources[0].Source!="first"||len(c.IncomingSources[0].Files)!=1||c.IncomingSources[0].Files[0]!="second.json"{t.Fatalf("incorrect comparison: %+v",c)}
 choose(c,"stale","incoming",409)
 choose(c,c.Token,"incoming",200)
 d,e:=dogByID(ctx,db,dog);must(e);if d.Colour!="Brindle"{t.Fatal(d)}
 c=get("conflicting sire")
 if !c.CanAccept||!strings.Contains(c.Current,"First Sire")||!strings.Contains(c.Incoming,"Second Sire"){t.Fatalf("incorrect parent comparison: %+v",c)}
 choose(c,c.Token,"incoming",200)
 d,e=dogByID(ctx,db,dog);must(e)
 p,e:=dogByID(ctx,db,*d.SireID);must(e);if p.Name!="Second Sire"{t.Fatal(p)}
 // Rejected field evidence must not recreate a review or overwrite the chosen value.
 tx,e=db.BeginTx(ctx,nil);must(e)
 _,e=storeRecord(ctx,tx,"first",a,dog);must(e)
 _,e=addParent(ctx,tx,dog,a.Sire,"sire","first",a.ID);must(e)
 must(tx.Commit())
 var count int
 must(db.QueryRow("SELECT count(*) FROM conflicts WHERE dog_id=$1 AND reason='conflicting colour' AND NOT resolved",dog).Scan(&count))
 if count!=0{t.Fatal("reviewed value reopened")}
 must(db.QueryRow("SELECT count(*) FROM conflicts WHERE dog_id=$1 AND reason='conflicting sire' AND NOT resolved",dog).Scan(&count))
 if count!=0{t.Fatal("previous parent report reopened")}
 d,e=dogByID(ctx,db,dog);must(e);if d.Colour!="Brindle"{t.Fatal(d)}
 // A source proposing a date that would be earlier than an existing sire must fail.
 b.DOB="2015-01-01"
 tx,e=db.BeginTx(ctx,nil);must(e)
 must(recordValueConflicts(ctx,tx,d,"second",b,"dob"))
 must(tx.Commit())
 c=get("conflicting birth date")
 choose(c,c.Token,"incoming",409)
 choose(c,c.Token,"current",200)
 d,e=dogByID(ctx,db,dog);must(e);if d.DOB!="2020-01-01"{t.Fatal(d)}
}

func TestIdentityCandidateReviewIntegration(t *testing.T){
 db:=testDB(t);ctx:=context.Background()
 tx,e:=db.BeginTx(ctx,nil);if e!=nil{t.Fatal(e)}
 must:=func(e error){t.Helper();if e!=nil{t.Fatal(e)}}
 seed:=Record{Ref:Ref{ID:"seed",Name:"Example Boxer",Sex:"M"},Colour:"Fawn"}
 dog,e:=storeRecord(ctx,tx,"seed",seed,0);must(e)
 first:=Sourced{Source:"registry-a",Record:Record{Ref:Ref{ID:"a",Name:"Example Boxer",Registry:"DEMO",Registration:"100",Sex:"M",DOB:"2020-01-01"},URL:"https://example.invalid/a",Sire:&Ref{ID:"sire",Name:"Example Sire",Sex:"M",DOB:"2017-01-01"}},Filenames:[]string{"a.json"}}
 second:=Sourced{Source:"registry-b",Record:Record{Ref:Ref{ID:"b",Name:"Example Boxer",Registry:"DEMO",Registration:"200",Sex:"F",DOB:"2021-01-01"},URL:"https://example.invalid/b"}}
 third:=Sourced{Source:"registry-c",Record:Record{Ref:Ref{ID:"c",Name:"Example Boxer",Registry:"DEMO",Registration:"300",Sex:"M",DOB:"2022-01-01"}}}
 existing,e:=storeRecord(ctx,tx,third.Source,third.Record,0);must(e)
 candidates:=[]Sourced{first,second,third}
 must(conflict(ctx,tx,dog,"lookup",strconv.FormatInt(dog,10),identityReviewReason,candidates))
 must(tx.Commit())
 get:=func()reviewItem{
  t.Helper()
  c,e:=scanReview(db.QueryRowContext(ctx,"SELECT "+reviewCols+" FROM conflicts WHERE dog_id=$1 AND reason=$2 AND NOT resolved",dog,identityReviewReason));must(e)
  must(prepareReview(ctx,db,&c));return c
 }
 choose:=func(c reviewItem,choice string,index,want int)int64{
  t.Helper()
  req:=httptest.NewRequest("POST","/api/conflicts/1/resolve",strings.NewReader(string(jsonBytes(map[string]any{"choice":choice,"token":c.Token,"candidate":index}))))
  req.SetPathValue("id",strconv.FormatInt(c.ID,10));w:=httptest.NewRecorder()
  App{DB:db}.resolveReview(w,req)
  if w.Code!=want{t.Fatalf("status %d want %d: %s",w.Code,want,w.Body.String())}
  var result struct{DogID int64 `json:"dog_id"`}
  if want==200{must(json.Unmarshal(w.Body.Bytes(),&result))}
  return result.DogID
 }
 c:=get()
 if !strings.Contains(string(c.CurrentRaw),`"source":"seed"`)||len(c.Candidates)!=3||!c.Candidates[0].CanMerge||!c.Candidates[0].CanSeparate||c.Candidates[1].CanMerge||!c.Candidates[1].CanSeparate||c.Candidates[2].CanMerge||c.Candidates[2].TargetDogID!=existing{t.Fatalf("incorrect candidate state %+v",c)}
 choose(c,"merge",2,409) // sex contradiction
 choose(c,"merge",3,409) // already assigned to another canonical dog
 if got:=choose(c,"merge",1,200);got!=dog{t.Fatalf("merge target %d",got)}
 choose(c,"separate",2,409) // stale decision token
 c=get()
 if c.Candidates[0].Decision!="merge"||c.Candidates[0].TargetDogID!=dog{t.Fatalf("missing merge decision %+v",c)}
 separate:=choose(c,"separate",2,200);if separate==0||separate==dog||separate==existing{t.Fatalf("incorrect separate dog %d",separate)}
 c=get()
 if got:=choose(c,"separate",3,200);got!=existing{t.Fatalf("created duplicate instead of reusing separate dog %d",got)}
 d,e:=dogByID(ctx,db,dog);must(e)
 if d.DOB!="2020-01-01"||d.Sex!="M"||d.Colour!="Fawn"||len(d.Registrations)!=1||d.Registrations[0].Registration!="100"||d.SireID==nil{t.Fatalf("merged dog %+v",d)}
 other,e:=dogByID(ctx,db,separate);must(e)
 if other.Sex!="F"||len(other.Registrations)!=1||other.Registrations[0].Registration!="200"{t.Fatalf("separate dog %+v",other)}
 var n int
 must(db.QueryRow("SELECT count(*) FROM dogs").Scan(&n));if n!=4{t.Fatalf("unexpected dogs %d",n)}
 must(db.QueryRow("SELECT count(*) FROM conflicts WHERE dog_id=$1 AND reason=$2 AND NOT resolved",dog,identityReviewReason).Scan(&n));if n!=0{t.Fatal("identity review not completed")}
 must(db.QueryRow("SELECT count(*) FROM source_locations WHERE dog_id=$1 AND location IN ('a.json','https://example.invalid/a')",dog).Scan(&n));if n!=2{t.Fatalf("source locations %d",n)}
 filtered,e:=excludeSeparateIdentity(ctx,db,dog,candidates);must(e)
 if len(filtered)!=1||filtered[0].Source!="registry-a"{t.Fatalf("separate identity not excluded %+v",filtered)}
 candidates[1].Record.DOB="2021-02-01"
 filtered,e=excludeSeparateIdentity(ctx,db,dog,candidates);must(e)
 if len(filtered)!=2{t.Fatalf("changed identity not reconsidered %+v",filtered)}
}

func TestKeepIndexedParentAndSourceLinkIntegration(t *testing.T){
 db:=testDB(t);ctx:=context.Background()
 tx,e:=db.BeginTx(ctx,nil);if e!=nil{t.Fatal(e)}
 must:=func(e error){t.Helper();if e!=nil{t.Fatal(e)}}
 rec:=Record{Ref:Ref{ID:"accepted",Name:"Example Boxer",Registry:"DEMO",Registration:"123",DOB:"2020-01-01",Sex:"M"},Sire:&Ref{ID:"sire",Name:"Indexed Sire",Sex:"M"},Dam:&Ref{ID:"dam",Name:"Indexed Dam",Sex:"F"}}
 dog,e:=storeRecord(ctx,tx,"accepted",rec,0);must(e)
 sire,e:=addParent(ctx,tx,dog,rec.Sire,"sire","accepted",rec.ID);must(e)
 dam,e:=addParent(ctx,tx,dog,rec.Dam,"dam","accepted",rec.ID);must(e)
 reportedSire:=Record{Ref:rec.Ref,Sire:&Ref{ID:"other-sire",Name:"Other Sire",Sex:"M"},URL:"https://example.invalid/sire-report"}
 reportedSire.ID="sire-report"
 must(catalogueImport(ctx,tx,"catalogue","sire-report.json",[]Record{reportedSire}))
 // This legacy-style conflict contains only a parent reference, not the
 // reporting dog's profile or URL. Recover the link from the catalogue.
 _,e=addParent(ctx,tx,dog,reportedSire.Sire,"sire","catalogue",reportedSire.ID);must(e)
 reportedDam:=Record{Ref:rec.Ref,Dam:&Ref{ID:"other-dam",Name:"Other Dam",Sex:"F"},URL:"https://example.invalid/dam-report"}
 reportedDam.ID="dam-report"
 _,e=storeRecord(ctx,tx,"registry",reportedDam,dog);must(e)
 // No source_locations row exists for this observation's profile URL.
 _,e=addParent(ctx,tx,dog,reportedDam.Dam,"dam","registry",reportedDam.ID);must(e)
 _,e=tx.ExecContext(ctx,"INSERT INTO source_locations(dog_id,source,source_id,kind,relation,location) VALUES($1,'registry','dam-report','lookup','record','https://example.invalid/lookup')",dog);must(e)
 must(tx.Commit())
 get:=func(reason string)reviewItem{
  t.Helper()
  c,e:=scanReview(db.QueryRowContext(ctx,"SELECT "+reviewCols+" FROM conflicts WHERE dog_id=$1 AND reason=$2 AND NOT resolved",dog,reason));must(e)
  must(prepareReview(ctx,db,&c));return c
 }
 choose:=func(c reviewItem,token string,want int){
  t.Helper()
  req:=httptest.NewRequest("POST","/api/conflicts/1/resolve",strings.NewReader(string(jsonBytes(map[string]string{"choice":"current_with_source","token":token}))))
  req.SetPathValue("id",strconv.FormatInt(c.ID,10));w:=httptest.NewRecorder()
  App{DB:db}.resolveReview(w,req)
  if w.Code!=want{t.Fatalf("HTTP %d want %d: %s",w.Code,want,w.Body.String())}
 }
 c:=get("conflicting sire")
 if !c.CanKeepSource||len(c.parentReportLocations)!=2{t.Fatalf("sire evidence %+v",c)}
 choose(c,"stale",409);choose(c,c.Token,200)
 c=get("conflicting dam")
 if !c.CanKeepSource||len(c.parentReportLocations)!=2{t.Fatalf("dam evidence %+v",c)}
 choose(c,c.Token,200)
 d,e:=dogByID(ctx,db,dog);must(e)
 if d.SireID==nil||*d.SireID!=sire||d.DamID==nil||*d.DamID!=dam{t.Fatalf("changed pedigree %+v",d)}
 locations,e:=dogSourceLocations(ctx,db,dog);must(e)
 found:=map[string]bool{}
 for _,loc:=range locations {found[loc.Relation+":"+loc.Kind+":"+loc.Location]=true}
 for _,expected:=range []string{"disputed_sire:file:sire-report.json","disputed_sire:url:https://example.invalid/sire-report","disputed_dam:url:https://example.invalid/dam-report","disputed_dam:lookup:https://example.invalid/lookup"}{if !found[expected]{t.Fatalf("missing source location %s: %+v",expected,locations)}}
 var n int
 must(db.QueryRow("SELECT count(*) FROM source_locations WHERE dog_id IN ($1,$2) AND relation LIKE 'disputed_%'",sire,dam).Scan(&n));if n!=0{t.Fatal("disputed report incorrectly attached to accepted parent")}
 must(db.QueryRow("SELECT count(*) FROM observations WHERE source='catalogue' AND source_id='sire-report'").Scan(&n));if n!=0{t.Fatal("disputed evidence created an identity mapping")}
 must(db.QueryRow("SELECT count(*) FROM conflicts WHERE dog_id=$1 AND resolved AND resolution='current_with_source'",dog).Scan(&n));if n!=2{t.Fatalf("resolved conflicts %d",n)}
 must(db.QueryRow("SELECT count(*) FROM dogs").Scan(&n));if n!=3{t.Fatalf("unexpected dogs %d",n)}
 // A parent conflict with no available location cannot use this action.
 tx,e=db.BeginTx(ctx,nil);must(e)
 _,e=addParent(ctx,tx,dog,reportedSire.Sire,"sire","unknown-source","no-location");must(e)
 must(tx.Commit())
 c=get("conflicting sire")
 if c.CanKeepSource{t.Fatalf("invented a source link %+v",c)}
 choose(c,c.Token,409)
}

func TestDirectDogIdentityMergeIntegration(t *testing.T){
 for _,duplicate:=range []bool{false,true}{
  name:="source only";if duplicate{name="linked duplicate"}
  t.Run(name,func(t *testing.T){
   db:=testDB(t);ctx:=context.Background()
   tx,e:=db.BeginTx(ctx,nil);if e!=nil{t.Fatal(e)}
   must:=func(e error){t.Helper();if e!=nil{t.Fatal(e)}}
   seed:=Ref{Name:"Hannibal Optima Grata",Sex:"M"}
   dog,e:=resolve(ctx,tx,"",seed,0);must(e)
   sire,e:=addParent(ctx,tx,dog,&Ref{Name:"Ego de Joanxichcan",Sex:"M"},"sire","manual","seed");must(e)
   dam,e:=addParent(ctx,tx,dog,&Ref{Name:"Anthea Optima Grata",Sex:"F"},"dam","manual","seed");must(e)
   report:=Record{Ref:Ref{ID:"107",Name:"Hannibal Optima grata",DOB:"2006-06-24",Sex:"M"},Colour:"Fawn",URL:"https://database.boxeren.dk/hund.php?hid=107",Sire:&Ref{ID:"106",Name:"Ego de Joanxichcan"},Dam:&Ref{ID:"109",Name:"Anthea Optima grata"}}
   var donor,child int64
   if duplicate{
    donor,e=storeRecord(ctx,tx,"boxeren",report,0);must(e)
    if donor==dog{t.Fatal("expected separate canonical record")}
    must(saveSourceLocations(ctx,tx,donor,Sourced{Source:"boxeren",Record:report},"record"))
    // The source's duplicate also has distinct but explicitly reported
    // parent records. Keep the selected dog's links and review the variants.
    _,e=addParent(ctx,tx,donor,report.Sire,"sire","boxeren",report.ID);must(e)
    _,e=addParent(ctx,tx,donor,report.Dam,"dam","boxeren",report.ID);must(e)
    child,e=resolve(ctx,tx,"",Ref{Name:"Known Child",DOB:"2010-01-01",Sex:"F"},0);must(e)
    must(setParent(ctx,tx,child,donor,"sire","boxeren",report.ID,report))
    _,e=tx.ExecContext(ctx,"INSERT INTO roots(dog_id,run) VALUES($1,1)",dog);must(e)
    _,e=tx.ExecContext(ctx,"INSERT INTO jobs(root_id,run,dog_id,direction,depth,state) VALUES($1,1,$1,'up',1,'paused'),($1,1,$2,'up',0,'queued')",dog,donor);must(e)
    _,e=tx.ExecContext(ctx,`INSERT INTO manual_queries(root_id,dog_id,job_id,run,depth,direction,source,reason,links)
     SELECT root_id,dog_id,id,run,depth,direction,'cedia','blocked','[]' FROM jobs WHERE dog_id IN ($1,$2)`,dog,donor);must(e)
   }
   must(conflict(ctx,tx,dog,"boxeren","107",dogIdentityReason,report))
   must(tx.Commit())
   get:=func()reviewItem{
    t.Helper();c,e:=scanReview(db.QueryRowContext(ctx,"SELECT "+reviewCols+" FROM conflicts WHERE dog_id=$1 AND reason=$2 AND NOT resolved",dog,dogIdentityReason));must(e)
    must(prepareReview(ctx,db,&c));return c
   }
   post:=func(c reviewItem,token string,want int){
    t.Helper();req:=httptest.NewRequest("POST","/api/conflicts/1/resolve",strings.NewReader(string(jsonBytes(map[string]string{"choice":"merge_dog","token":token}))))
    req.SetPathValue("id",strconv.FormatInt(c.ID,10));w:=httptest.NewRecorder();App{DB:db}.resolveReview(w,req)
    if w.Code!=want{t.Fatalf("HTTP %d want %d: %s",w.Code,want,w.Body.String())}
   }
   c:=get();if !c.CanMergeDog||c.MergeFrom!=donor{t.Fatalf("merge unavailable %+v",c)}
   post(c,"stale",409);post(c,c.Token,200)
   d,e:=dogByID(ctx,db,dog);must(e)
   if d.Name!=seed.Name||d.DOB!=report.DOB||d.Colour!="Fawn"||*d.SireID!=sire||*d.DamID!=dam{t.Fatalf("incorrect merged dog %+v",d)}
   ids,e:=sourceIDs(ctx,db,dog);must(e);if !ids["boxeren"]["107"]{t.Fatal("source identity not retained")}
   var n int
   must(db.QueryRow("SELECT count(*) FROM source_locations WHERE dog_id=$1 AND location=$2",dog,report.URL).Scan(&n));if n!=1{t.Fatalf("source link count %d",n)}
   if duplicate{
    must(db.QueryRow("SELECT count(*) FROM dogs WHERE id=$1",donor).Scan(&n));if n!=0{t.Fatal("duplicate not absorbed")}
    must(db.QueryRow("SELECT count(*) FROM dogs WHERE id=$1 AND sire_id=$2",child,dog).Scan(&n));if n!=1{t.Fatal("offspring not transferred")}
    must(db.QueryRow("SELECT count(*) FROM dog_merge_history WHERE absorbed_id=$1 AND survivor_id=$2",donor,dog).Scan(&n));if n!=1{t.Fatal("merge audit missing")}
    must(db.QueryRow("SELECT count(*) FROM jobs WHERE dog_id=$1 AND state='paused' AND depth=0",dog).Scan(&n));if n!=1{t.Fatal("queue state not preserved")}
    must(db.QueryRow("SELECT count(*) FROM manual_queries WHERE dog_id=$1 AND state='pending'",dog).Scan(&n));if n!=1{t.Fatal("manual requests lost or duplicated")}
    must(db.QueryRow("SELECT count(*) FROM conflicts WHERE dog_id=$1 AND reason IN ('conflicting sire','conflicting dam') AND NOT resolved",dog).Scan(&n));if n!=2{t.Fatal("alternative parent evidence not retained")}
   }
  })
 }
}

func TestDirectDogMergeRejectsContradictoryIdentity(t *testing.T){
 db:=testDB(t);ctx:=context.Background()
 tx,e:=db.BeginTx(ctx,nil);if e!=nil{t.Fatal(e)}
 dog,e:=resolve(ctx,tx,"",Ref{Name:"Example Boxer",Registry:"NHSB",Registration:"123",DOB:"2020-01-01",Sex:"M"},0);if e!=nil{t.Fatal(e)}
 if e=tx.Commit();e!=nil{t.Fatal(e)}
 d,e:=dogByID(ctx,db,dog);if e!=nil{t.Fatal(e)}
 for _,r:=range []Ref{{ID:"a",Name:d.Name,Registry:"NHSB",Registration:"456"},{ID:"b",Name:d.Name,DOB:"2021-01-01"},{ID:"c",Name:d.Name,Sex:"F"}}{
  p,e:=directDogMergePlan(ctx,db,d,"source",r.ID,Record{Ref:r})
  if e!=nil||p.Allowed||p.Blocked==""{t.Fatalf("accepted conflicting identity %+v %v",p,e)}
 }
}
