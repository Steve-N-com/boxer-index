package main

import (
 "context"
 "encoding/json"
 "fmt"
 "net/http/httptest"
 "strings"
 "testing"
)

func TestManualMergeChoices(t *testing.T){
 a:=Dog{ID:1,Name:"First",Registrations:[]Ref{{Registry:"lof",Registration:"13697523846"}}}
 b:=Dog{ID:2,Name:"Second",Registrations:[]Ref{{Registry:"lof",Registration:"13697523849"},{Registry:"nhsb",Registration:"123"}}}
 p:=manualMergePreview{Survivor:a,Donor:b,Fields:[]manualMergeField{
  {Key:"name",Label:"Name",Options:[]manualMergeOption{{Value:"First"},{Value:"Second"}}},
  {Key:"registration:lof",Options:[]manualMergeOption{{Value:"13697523846"}}},
  {Key:"registration:nhsb",Options:[]manualMergeOption{{Value:"123"}}},
 }}
 if _,e:=chooseManualMerge(p,nil);e==nil{t.Fatal("missing explicit choice accepted")}
 if _,e:=chooseManualMerge(p,map[string]string{"name":"Forged"});e==nil{t.Fatal("forged choice accepted")}
 d,e:=chooseManualMerge(p,map[string]string{"name":"Second"});if e!=nil{t.Fatal(e)}
 if d.ID!=a.ID||d.Name!="Second"||len(d.Registrations)!=3{t.Fatalf("incorrect selection: %+v",d)}
}

func TestManualDogMergeIntegration(t *testing.T){
 db:=testDB(t);ctx:=context.Background()
 tx,e:=db.BeginTx(ctx,nil);if e!=nil{t.Fatal(e)}
 must:=func(e error){t.Helper();if e!=nil{t.Fatal(e)}}
 a:=Record{Ref:Ref{ID:"first",Name:"Dog One",DOB:"2018-01-01",Sex:"M",Registry:"NHSB",Registration:"111"},Colour:"Fawn",URL:"https://example.invalid/first"}
 b:=Record{Ref:Ref{ID:"second",Name:"Dog Two",DOB:"2018-01-02",Sex:"M",Registry:"NHSB",Registration:"222"},Colour:"Brindle",URL:"https://example.invalid/second"}
 keep,e:=storeRecord(ctx,tx,"first",a,0);must(e)
 donor,e:=storeRecord(ctx,tx,"second",b,0);must(e)
 must(saveSourceLocations(ctx,tx,keep,Sourced{Source:"first",Record:a},"record"))
 must(saveSourceLocations(ctx,tx,donor,Sourced{Source:"second",Record:b},"record"))
 sireA,e:=addParent(ctx,tx,keep,&Ref{Name:"First sire",Sex:"M",DOB:"2010-01-01"},"sire","first","first");must(e)
 sireB,e:=addParent(ctx,tx,donor,&Ref{Name:"Second sire",Sex:"M",DOB:"2011-01-01"},"sire","second","second");must(e)
 dam,e:=addParent(ctx,tx,donor,&Ref{Name:"Only dam",Sex:"F",DOB:"2012-01-01"},"dam","second","second");must(e)
 for i,parent:=range []int64{keep,donor}{
  child,e:=resolve(ctx,tx,"",Ref{Name:fmt.Sprintf("Child %d",i),DOB:"2020-01-01",Sex:"F"},0);must(e)
  must(setParent(ctx,tx,child,parent,"sire","test","child",nil))
 }
 _,e=tx.ExecContext(ctx,"INSERT INTO roots(dog_id,run) VALUES($1,1)",keep);must(e)
 _,e=tx.ExecContext(ctx,"INSERT INTO jobs(root_id,run,dog_id,direction,depth,state) VALUES($1,1,$1,'up',1,'paused'),($1,1,$2,'up',0,'queued')",keep,donor);must(e)
 must(tx.Commit())
 request:=func(method string,body any,want int) *httptest.ResponseRecorder{
  t.Helper();r:=httptest.NewRequest(method,"/merge",strings.NewReader(string(jsonBytes(body))))
  r.SetPathValue("id",fmt.Sprint(keep));r.SetPathValue("other",fmt.Sprint(donor))
  w:=httptest.NewRecorder();App{DB:db}.manualDogMerge(w,r)
  if w.Code!=want{t.Fatalf("HTTP %d want %d: %s",w.Code,want,w.Body.String())}
  return w
 }
 var p manualMergePreview
 must(json.Unmarshal(request("GET",nil,200).Body.Bytes(),&p))
 if p.Blocked!=""||p.Children!=2||p.Token==""{t.Fatalf("unexpected preview %+v",p)}
 choices:=map[string]string{"name":b.Name,"dob":b.DOB,"colour":a.Colour,"sire":fmt.Sprint(sireB),"registration:nhsb":"222"}
 request("POST",map[string]any{"token":"stale","choices":choices},409)
 request("POST",map[string]any{"token":p.Token,"choices":map[string]string{}},400)
 request("POST",map[string]any{"token":p.Token,"choices":choices},200)
 d,e:=dogByID(ctx,db,keep);must(e)
 if d.Name!=b.Name||d.DOB!=b.DOB||d.Colour!=a.Colour||d.SireID==nil||*d.SireID!=sireB||d.DamID==nil||*d.DamID!=dam||len(d.Registrations)!=1||d.Registrations[0].Registration!="222"{t.Fatalf("incorrect merged dog: %+v (old sire %d)",d,sireA)}
 count:=func(want int,query string,args ...any){t.Helper();var n int;must(db.QueryRow(query,args...).Scan(&n));if n!=want{t.Fatalf("%s: count %d want %d",query,n,want)}}
 count(0,"SELECT count(*) FROM dogs WHERE id=$1",donor)
 count(2,"SELECT count(*) FROM dogs WHERE sire_id=$1",keep)
 count(2,"SELECT count(*) FROM observations WHERE dog_id=$1 AND source_id IN ('first','second')",keep)
 count(2,"SELECT count(*) FROM source_locations WHERE dog_id=$1 AND relation='record'",keep)
 count(1,"SELECT count(*) FROM dog_merge_history WHERE absorbed_id=$1 AND survivor_id=$2",donor,keep)
 count(1,"SELECT count(*) FROM conflicts WHERE dog_id=$1 AND reason='manual dog merge' AND resolved",keep)
 count(1,"SELECT count(*) FROM jobs WHERE dog_id=$1 AND state='paused' AND depth=0",keep)
 count(1,"SELECT count(*) FROM dogs WHERE id=$1",sireA)
}

func TestManualMergeRejectsAncestorAndInvalidOffspringIntegration(t *testing.T){
 db:=testDB(t);ctx:=context.Background()
 tx,e:=db.BeginTx(ctx,nil);if e!=nil{t.Fatal(e)};defer tx.Rollback()
 must:=func(e error){t.Helper();if e!=nil{t.Fatal(e)}}
 parent,e:=resolve(ctx,tx,"",Ref{Name:"Parent",Sex:"M",DOB:"2010-01-01"},0);must(e)
 child,e:=resolve(ctx,tx,"",Ref{Name:"Child",Sex:"F",DOB:"2015-01-01"},0);must(e)
 must(setParent(ctx,tx,child,parent,"sire","test","child",nil))
 p,e:=prepareManualMerge(ctx,tx,parent,child);must(e)
 if p.Blocked==""{t.Fatal("ancestor merge not blocked")}
 other,e:=resolve(ctx,tx,"",Ref{Name:"Other",Sex:"M",DOB:"2018-01-01"},0);must(e)
 d,e:=dogByID(ctx,tx,parent);must(e);d.DOB="2018-01-01"
 reason,e:=validateManualMerge(ctx,tx,d,other);must(e)
 if reason==""{t.Fatal("offspring chronology was not checked")}
 d.DOB="2010-01-01";d.Sex="F"
 reason,e=validateManualMerge(ctx,tx,d,other);must(e)
 if reason==""{t.Fatal("offspring parent role was not checked")}
}
