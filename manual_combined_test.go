package main

import (
 "context"
 "encoding/json"
 "net/http/httptest"
 "strings"
 "testing"
)

func combinedFixture(t *testing.T) manualInput {
 t.Helper()
 return manualInput{URL:fullSCCActualURL,Mode:"combined",
  Pedigree:&manualPage{Text:fullSCCSummary+fullSCCChart+fullSCCFooter},
  Descendants:&manualPage{Text:copiedSCCDescendants(t)}}
}

func TestManualCombinedPages(t *testing.T){
 in:=combinedFixture(t)
 dog:=fullSCCDog()
 task:=manualQuery{Source:sccSource,Direction:"manual"}
 p,e:=manualParse(task,dog,nil,in,true,-1)
 if e!=nil||len(p.Profiles)!=1||len(p.Ancestors)!=30||len(p.Children)!=51||p.Token==""{t.Fatalf("combined profile %d ancestors %d children %d: %v",len(p.Profiles),len(p.Ancestors),len(p.Children),e)}
 if len(p.Warnings)!=3{t.Fatalf("warnings %+v",p.Warnings)}
 // Profile evidence must verify the selected URL for a table-only paste
 // without any previous stored source identity.
 in.Descendants=&manualPage{Text:"Nom\tSexe\tNuméro LOF\nExample Puppy\tFemelle\t170000"}
 p,e=manualParse(task,dog,nil,in,true,2)
 if e!=nil||len(p.Ancestors)!=6||len(p.Children)!=1||len(p.Profiles)!=1{t.Fatalf("table-only children %+v %v",p,e)}
 // Reject the mismatched descendants field without losing the verified pedigree.
 in=combinedFixture(t)
 in.Descendants.Text=strings.Replace(in.Descendants.Text,"153358/22256","153359/22256",1)
 p,e=manualParse(task,dog,nil,in,true,-1)
 if e!=nil||len(p.Children)!=0||len(p.Ancestors)!=30||strings.Join(p.SkippedSections,",")!="descendants"{t.Fatalf("contradictory descendants not isolated: %+v %v",p,e)}
 in=combinedFixture(t);in.Descendants=nil
 p,e=manualParse(task,dog,nil,in,false,-1)
 if e!=nil||len(p.Ancestors)!=30||len(p.Children)!=0{t.Fatalf("pedigree only %+v %v",p,e)}
 in=combinedFixture(t);in.Pedigree=nil
 p,e=manualParse(task,dog,nil,in,true,-1)
 if e!=nil||len(p.Children)!=51||len(p.Ancestors)!=0{t.Fatalf("descendants only %+v %v",p,e)}
 in.Descendants=nil
 if _,e=manualParse(task,dog,nil,in,true,-1);e==nil{t.Fatal("empty combined submission accepted")}
}

func TestManualDogCombinedSaveWithoutRoot(t *testing.T){
 db:=testDB(t)
 if _,e:=db.Exec(`INSERT INTO dogs(id,name,norm,dob,sex) VALUES(1,'Over The Moon Con Tilia','overthemooncontilia','2018-04-25','M');
 INSERT INTO registrations(registry,number,dog_id) VALUES('lof','15335822256',1);
 SELECT setval('dogs_id_seq',1);`);e!=nil{t.Fatal(e)}
 a:=App{DB:db}
 get:=httptest.NewRequest("GET","/api/dogs/1/manual",nil);get.SetPathValue("id","1")
 w:=httptest.NewRecorder();a.manualDogDetail(w,get)
 if w.Code!=200||!strings.Contains(w.Body.String(),`"standalone":true`){t.Fatalf("detail %d %s",w.Code,w.Body.String())}
 in:=combinedFixture(t)
 post:=func(want int)[]byte{
  t.Helper()
  r:=httptest.NewRequest("POST","/api/dogs/1/manual?source=centrale-canine",strings.NewReader(string(jsonBytes(in))))
  r.SetPathValue("id","1");w:=httptest.NewRecorder();a.manualDogSubmit(w,r)
  if w.Code!=want{t.Fatalf("HTTP %d want %d: %s",w.Code,want,w.Body.String())}
  return w.Body.Bytes()
 }
 var p manualPreview
 for pass:=0;pass<2;pass++{
  in.Token=""
  if e:=json.Unmarshal(post(200),&p);e!=nil||len(p.Ancestors)!=30||len(p.Children)!=51{t.Fatalf("preview %+v %v",p,e)}
  if pass==0{
   var n int
   if e:=db.QueryRow("SELECT count(*) FROM dogs").Scan(&n);e!=nil||n!=1{t.Fatalf("preview changed database %d %v",n,e)}
   in.Token="wrong";post(409)
  }
  in.Token=p.Token;post(200)
  var n int
  if e:=db.QueryRow("SELECT count(*) FROM dogs").Scan(&n);e!=nil||n!=90{t.Fatalf("canonical dogs %d %v",n,e)}
  if e:=db.QueryRow("SELECT count(*) FROM dogs WHERE sire_id=1").Scan(&n);e!=nil||n!=51{t.Fatalf("offspring %d %v",n,e)}
  if e:=db.QueryRow("SELECT count(*) FROM dogs WHERE id=1 AND sire_id IS NOT NULL AND dam_id IS NOT NULL").Scan(&n);e!=nil||n!=1{t.Fatalf("parents %d %v",n,e)}
  if e:=db.QueryRow("SELECT (SELECT count(*) FROM roots)+(SELECT count(*) FROM jobs)+(SELECT count(*) FROM manual_queries)").Scan(&n);e!=nil||n!=0{t.Fatalf("standalone created indexing tasks %d %v",n,e)}
 }
}

func TestQueuedCombinedDoesNotScheduleOtherDirection(t *testing.T){
 db:=testDB(t);ctx:=context.Background()
 if _,e:=db.Exec(`INSERT INTO dogs(id,name,norm,dob,sex) VALUES(1,'Over The Moon Con Tilia','overthemooncontilia','2018-04-25','M');
 INSERT INTO registrations(registry,number,dog_id) VALUES('lof','15335822256',1);
 INSERT INTO roots(dog_id,run,ancestors,ancestor_limit) VALUES(1,1,true,2);
 INSERT INTO jobs(id,root_id,run,dog_id,direction,depth,state) VALUES(1,1,1,1,'up',0,'done');
 SELECT setval('dogs_id_seq',1);SELECT setval('jobs_id_seq',1);`);e!=nil{t.Fatal(e)}
 j:=Job{ID:1,RootID:1,Run:1,DogID:1,Direction:"up"}
 if e:=saveManualFailures(ctx,db,j,map[string]manualFailure{sccSource:{reason:"HTTP 403"}});e!=nil{t.Fatal(e)}
 a:=App{DB:db};in:=combinedFixture(t)
 post:=func()[]byte{
  t.Helper()
  r:=httptest.NewRequest("POST","/api/manual-queries/1/paste",strings.NewReader(string(jsonBytes(in))))
  r.SetPathValue("id","1");w:=httptest.NewRecorder();a.manualSubmit(w,r)
  if w.Code!=200{t.Fatalf("HTTP %d: %s",w.Code,w.Body.String())}
  return w.Body.Bytes()
 }
 var p manualPreview
 if e:=json.Unmarshal(post(),&p);e!=nil||len(p.Ancestors)!=6||len(p.Children)!=51{t.Fatalf("preview %+v %v",p,e)}
 in.Token=p.Token;post()
 var n int
 if e:=db.QueryRow("SELECT count(*) FROM jobs WHERE direction='down'").Scan(&n);e!=nil||n!=0{t.Fatalf("unexpected descendant jobs %d %v",n,e)}
 if e:=db.QueryRow("SELECT count(*) FROM jobs WHERE direction='up' AND depth>0").Scan(&n);e!=nil||n!=6{t.Fatalf("ancestor jobs %d %v",n,e)}
 if e:=db.QueryRow("SELECT count(*) FROM dogs WHERE sire_id=1").Scan(&n);e!=nil||n!=51{t.Fatalf("offspring %d %v",n,e)}
}


func TestManualCombinedPartialPreview(t *testing.T){
 task:=manualQuery{Source:sccSource,Direction:"manual"}
 in:=combinedFixture(t)
 in.Pedigree.Text="unrecognised clipboard content"
 p,e:=manualParse(task,fullSCCDog(),nil,in,true,-1)
 if e!=nil||len(p.Children)!=51||len(p.Ancestors)!=0||len(p.Profiles)!=1||strings.Join(p.SkippedSections,",")!="pedigree"||p.Token==""{t.Fatalf("descendants independently verified: %+v %v",p,e)}
 up,down:=manualAcceptedDirections(p,true,true)
 if up||!down{t.Fatal("rejected pedigree authorized parent writes")}
 in.Descendants.Text="Nom\tSexe\tNuméro LOF\nExample Puppy\tFemelle\t170000"
 if _,e=manualParse(task,fullSCCDog(),nil,in,true,-1);e==nil{t.Fatal("unverified table accepted using failed pedigree")}
 in=combinedFixture(t)
 in.Pedigree.Text=strings.ReplaceAll(in.Pedigree.Text,"Afficher les collatérauxElite V.d. Apenmolen","")
 p,e=manualParse(task,fullSCCDog(),nil,in,true,-1)
 if e!=nil||len(p.Children)!=51||len(p.Ancestors)!=2||len(p.SkippedSections)!=0{t.Fatalf("partial chart and valid children: %+v %v",p,e)}
 in.Pedigree.Text="invalid";in.Descendants.Text="invalid"
 if _,e=manualParse(task,fullSCCDog(),nil,in,true,-1);e==nil{t.Fatal("both invalid fields accepted")}
}

func TestQueuedCombinedPartialSaveKeepsTaskPending(t *testing.T){
 db:=testDB(t);ctx:=context.Background()
 if _,e:=db.Exec(`INSERT INTO dogs(id,name,norm,dob,sex) VALUES(1,'Over The Moon Con Tilia','overthemooncontilia','2018-04-25','M');
 INSERT INTO registrations(registry,number,dog_id) VALUES('lof','15335822256',1);
 INSERT INTO roots(dog_id,run,ancestors,ancestor_limit) VALUES(1,1,true,2);
 INSERT INTO jobs(id,root_id,run,dog_id,direction,depth,state) VALUES(1,1,1,1,'up',0,'done');
 SELECT setval('dogs_id_seq',1);SELECT setval('jobs_id_seq',1);`);e!=nil{t.Fatal(e)}
 j:=Job{ID:1,RootID:1,Run:1,DogID:1,Direction:"up"}
 if e:=saveManualFailures(ctx,db,j,map[string]manualFailure{sccSource:{reason:"HTTP 403"}});e!=nil{t.Fatal(e)}
 a:=App{DB:db};in:=combinedFixture(t);in.Pedigree.Text="unrecognised clipboard";in.Finish=true
 post:=func()[]byte{
  t.Helper()
  r:=httptest.NewRequest("POST","/api/manual-queries/1/paste",strings.NewReader(string(jsonBytes(in))))
  r.SetPathValue("id","1");w:=httptest.NewRecorder();a.manualSubmit(w,r)
  if w.Code!=200{t.Fatalf("HTTP %d: %s",w.Code,w.Body.String())}
  return w.Body.Bytes()
 }
 var p manualPreview
 if e:=json.Unmarshal(post(),&p);e!=nil||len(p.Children)!=51||strings.Join(p.SkippedSections,",")!="pedigree"{t.Fatalf("preview %+v %v",p,e)}
 in.Token=p.Token
 var result struct{Finished bool `json:"finished"`;Skipped []string `json:"skipped_sections"`}
 if e:=json.Unmarshal(post(),&result);e!=nil||result.Finished||strings.Join(result.Skipped,",")!="pedigree"{t.Fatalf("partial save response %+v %v",result,e)}
 var n int
 if e:=db.QueryRow("SELECT count(*) FROM dogs WHERE sire_id=1").Scan(&n);e!=nil||n!=51{t.Fatalf("offspring %d %v",n,e)}
 if e:=db.QueryRow("SELECT count(*) FROM dogs WHERE id=1 AND sire_id IS NULL AND dam_id IS NULL").Scan(&n);e!=nil||n!=1{t.Fatalf("unexpected ancestors %d %v",n,e)}
 if e:=db.QueryRow("SELECT count(*) FROM jobs WHERE depth>0").Scan(&n);e!=nil||n!=0{t.Fatalf("unexpected follow-up jobs %d %v",n,e)}
 if e:=db.QueryRow("SELECT count(*) FROM manual_queries WHERE state='pending'").Scan(&n);e!=nil||n!=1{t.Fatalf("task was closed %d %v",n,e)}
}
