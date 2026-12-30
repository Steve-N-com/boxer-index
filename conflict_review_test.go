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
