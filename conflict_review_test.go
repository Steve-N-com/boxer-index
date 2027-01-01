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
