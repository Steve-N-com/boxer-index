package main

import (
 "context"
 "encoding/json"
 "net/http/httptest"
 "strconv"
 "strings"
 "testing"
)

func TestRegistrationCompatibility(t *testing.T){
 for _,tc:=range []struct{registry,a,b string; compatible bool}{
  {"LOF","13697523846","136975/23849",true},
  {"lof","136975/23846","136975 / 23849",true},
  {"lof","136975","136975/23849",true},
  {"lof","136975","13697523849",true},
  {"lof","13697523846","136976/23849",false},
  {"lof","136975/23846","136976/23846",false},
  {"lof","1369752384","136975/23849",false}, // ambiguous compact split
  {"lof","136975/2384","136975/23849",false},
  {"lof","136975-23846","136975/23849",false}, // unrecognized separator
  {"lof","13697523846","136975/23846",true}, // exact normalized number
  {"NHSB","13697523846","136975/23849",false},
  {"NHSB","123 456","123456",true},
 }{
  a,b:=Ref{Registry:tc.registry,Registration:tc.a},Ref{Registry:tc.registry,Registration:tc.b}
  if got:=!a.NumberDifferent(b);got!=tc.compatible{t.Errorf("%s %q vs %q: compatible=%v want %v",tc.registry,tc.a,tc.b,got,tc.compatible)}
  if got:=!b.NumberDifferent(a);got!=tc.compatible{t.Errorf("asymmetric compatibility: %+v",tc)}
 }
 a,b:=Ref{Registry:"LOF",Registration:"13697523846"},Ref{Registry:"LOF",Registration:"136975/23849"}
 if registrationKey(a)==registrationKey(b){t.Fatal("compatibility must not change exact ownership keys")}
}

func TestLOFAliasMergeIntegration(t *testing.T){
 for _,duplicate:=range []bool{false,true}{
  name:="source-only";if duplicate{name="existing duplicate"}
  t.Run(name,func(t *testing.T){
   db:=testDB(t);ctx:=context.Background()
   must:=func(e error){t.Helper();if e!=nil{t.Fatal(e)}}
   tx,e:=db.BeginTx(ctx,nil);must(e)
   indexed:=Record{Ref:Ref{ID:"first",Name:"Same Boxer",Registry:"LOF",Registration:"13697523846",Sex:"M"}}
   dog,e:=storeRecord(ctx,tx,"first",indexed,0);must(e)
   report:=Sourced{Source:"second",Record:Record{Ref:Ref{ID:"second",Name:indexed.Name,Registry:"LOF",Registration:"136975/23849",Sex:"M",DOB:"2020-01-01"},URL:"https://example.invalid/second"}}
   var donor int64
   if duplicate{
    donor,e=storeRecord(ctx,tx,report.Source,report.Record,0);must(e)
    if donor==dog{t.Fatal("base aliases alone must not automatically merge records")}
   }
   must(conflict(ctx,tx,dog,"lookup",strconv.FormatInt(dog,10),identityReviewReason,[]Sourced{report}))
   must(tx.Commit())
   d,e:=dogByID(ctx,db,dog);must(e)
   plan,e:=directDogMergePlan(ctx,db,d,report.Source,report.Record.ID,report.Record);must(e)
   if !plan.Allowed||plan.Donor.ID!=donor||!strings.Contains(plan.Warning,"share base 136975"){t.Fatalf("direct merge unavailable %+v",plan)}
   different:=report.Record;different.Registration="136976/23849"
   blocked,e:=directDogMergePlan(ctx,db,d,report.Source,different.ID,different);must(e)
   if blocked.Allowed||!strings.Contains(blocked.Blocked,"Registration"){t.Fatalf("different base was not blocked: %+v",blocked)}
   c,e:=scanReview(db.QueryRowContext(ctx,"SELECT "+reviewCols+" FROM conflicts WHERE dog_id=$1 AND reason=$2 AND NOT resolved",dog,identityReviewReason));must(e)
   must(prepareReview(ctx,db,&c))
   if len(c.Candidates)!=1||!c.Candidates[0].CanMerge||c.Candidates[0].MergeFrom!=donor||!strings.Contains(c.Candidates[0].MergeWarning,"share base 136975"){t.Fatalf("ambiguous merge unavailable %+v",c.Candidates)}
   choose:=func(c reviewItem,body map[string]any){
    t.Helper()
    body["token"]=c.Token
    req:=httptest.NewRequest("POST","/api/conflicts/1/resolve",strings.NewReader(string(jsonBytes(body))))
    req.SetPathValue("id",strconv.FormatInt(c.ID,10));w:=httptest.NewRecorder()
    App{DB:db}.resolveReview(w,req)
    if w.Code!=200{t.Fatalf("status %d: %s",w.Code,w.Body.String())}
   }
   choose(c,map[string]any{"choice":"merge","candidate":1})
   d,e=dogByID(ctx,db,dog);must(e)
   if len(d.Registrations)!=2||d.Registrations[0].Registration!="13697523846"||d.Registrations[1].Registration!="13697523849"{t.Fatalf("registration aliases not retained %+v",d.Registrations)}
   if duplicate{
    var n int
    must(db.QueryRow("SELECT count(*) FROM dogs WHERE id=$1",donor).Scan(&n));if n!=0{t.Fatal("duplicate remains")}
   }
   for _,number:=range []string{"13697523846","136975/23849"}{
    owners,e:=identityOwners(ctx,db,"",Ref{Registry:"LOF",Registration:number});must(e)
    if len(owners)!=1||!owners[dog]{t.Fatalf("wrong exact registration owner for %s: %v",number,owners)}
   }
   owners,e:=identityOwners(ctx,db,"",Ref{Registry:"LOF",Registration:"136975/23850"});must(e)
   if len(owners)!=0{t.Fatalf("unseen alias must not be a strong ownership key: %v",owners)}
   var raw []byte
   must(db.QueryRow("SELECT payload FROM observations WHERE source='second' AND source_id='second'").Scan(&raw))
   var record Record;must(json.Unmarshal(raw,&record))
   if record.Registration!=report.Record.Registration{t.Fatalf("raw report lost: %+v",record)}

   tx,e=db.BeginTx(ctx,nil);must(e)
   equivalent:=report.Record;equivalent.Registration="136975/23850"
   must(recordValueConflicts(ctx,tx,d,report.Source,equivalent,"registration"))
   var n int
   must(tx.QueryRowContext(ctx,"SELECT count(*) FROM conflicts WHERE dog_id=$1 AND reason='conflicting registration' AND NOT resolved",dog).Scan(&n));if n!=0{t.Fatal("equivalent LOF alias generated a registration conflict")}
   // A truly different base must still be reviewed as a conflicting value.
   changed:=report.Record;changed.Registration="136976/23849"
   must(recordValueConflicts(ctx,tx,d,report.Source,changed,"registration"))
   must(tx.Commit())
   c,e=scanReview(db.QueryRowContext(ctx,"SELECT "+reviewCols+" FROM conflicts WHERE dog_id=$1 AND reason='conflicting registration' AND NOT resolved",dog));must(e)
   must(prepareReview(ctx,db,&c))
   if !strings.Contains(c.Current,"13697523846")||!strings.Contains(c.Current,"13697523849"){t.Fatalf("review omitted current aliases: %s",c.Current)}
   option:=0
   for _,o:=range c.ValueOptions{if o.CanAccept&&strings.Contains(o.Value,"136976/23849"){option=o.ID}}
   if option==0{t.Fatalf("new base is not reviewable: %+v",c.ValueOptions)}
   choose(c,map[string]any{"choice":"value_choice","option":option})
   d,e=dogByID(ctx,db,dog);must(e)
   if len(d.Registrations)!=1||d.Registrations[0].Registration!="13697623849"{t.Fatalf("registration replacement did not replace alias set: %+v",d.Registrations)}
   tx,e=db.BeginTx(ctx,nil);must(e)
   must(recordValueConflicts(ctx,tx,d,report.Source,equivalent,"registration"))
   must(tx.Commit())
   must(db.QueryRow("SELECT count(*) FROM conflicts WHERE dog_id=$1 AND reason='conflicting registration' AND NOT resolved",dog).Scan(&n));if n!=0{t.Fatal("rejected old base reopened via another suffix")}
  })
 }
}
