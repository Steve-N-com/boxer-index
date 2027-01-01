package main

import (
 "context"
 "encoding/json"
 "net/http/httptest"
 "strings"
 "strconv"
 "testing"
)

func TestManualGroupSummary(t *testing.T){
 members:=[]manualQuery{
  {ID:1,DogID:9,Source:sccSource,Direction:"down",Reason:"blocked",Links:[]string{sccOrigin+sccSearchPath}},
  {ID:2,DogID:9,Source:sccSource,Direction:"up-offspring",Reason:"blocked",Links:[]string{fullSCCActualURL,sccOrigin+sccSearchPath}},
  {ID:3,DogID:9,Source:sccSource,Direction:"up-offspring",Reason:"timeout",Links:[]string{fullSCCActualURL}},
 }
 group:=manualGroupSummary(members)
 if group.ID!=1||group.TaskCount!=3||strings.Join(group.Directions,",")!="down,up-offspring"||group.Reason!="blocked; timeout"||len(group.Links)!=2||group.Links[0]!=fullSCCActualURL{t.Fatalf("group %+v",group)}
 if members[0].Links[0]!=sccOrigin+sccSearchPath{t.Fatal("modified original request")}
}

func TestManualGroupSharedEvidence(t *testing.T){
 for _,partial:=range []bool{false,true}{
  name:="both";if partial{name="separate sections"}
  t.Run(name,func(t *testing.T){
   db:=testDB(t);ctx:=context.Background()
   if _,e:=db.Exec(`INSERT INTO dogs(id,name,norm,dob,sex) VALUES(1,'Over The Moon Con Tilia','overthemooncontilia','2018-04-25','M'),(2,'Other Root','otherroot',NULL,'');
   INSERT INTO registrations(registry,number,dog_id) VALUES('lof','15335822256',1);
   INSERT INTO roots(dog_id,run,ancestors,ancestor_limit,offspring,offspring_limit,offspring_ancestors) VALUES(1,1,true,3,true,1,true),(2,1,true,2,true,2,false);
   INSERT INTO jobs(id,root_id,run,dog_id,direction,depth,state) VALUES(1,1,1,1,'up-offspring',0,'done'),(2,1,1,1,'down',0,'done'),(3,2,1,1,'up',1,'done'),(4,2,1,1,'down',1,'cancelled');
   SELECT setval('dogs_id_seq',2);SELECT setval('jobs_id_seq',4);`);e!=nil{t.Fatal(e)}
   jobs:=[]Job{{ID:1,RootID:1,Run:1,DogID:1,Direction:"up-offspring"},{ID:2,RootID:1,Run:1,DogID:1,Direction:"down"},{ID:3,RootID:2,Run:1,DogID:1,Direction:"up",Depth:1},{ID:4,RootID:2,Run:1,DogID:1,Direction:"down",Depth:1}}
   for _,j:=range jobs{if e:=saveManualFailures(ctx,db,j,map[string]manualFailure{sccSource:{reason:"HTTP 403",links:[]string{fullSCCActualURL}}});e!=nil{t.Fatal(e)}}
   if e:=saveManualFailures(ctx,db,jobs[0],map[string]manualFailure{afSource:{reason:"HTTP 403"}});e!=nil{t.Fatal(e)}
   a:=App{DB:db}
   // Pagination operates on dog/registry groups rather than raw tasks.
   req:=httptest.NewRequest("GET","/api/manual-queries?page=1&page_size=1",nil);w:=httptest.NewRecorder();a.manualList(w,req)
   var list struct{Items []manualQuery `json:"items"`;Total int `json:"total"`}
   if e:=json.Unmarshal(w.Body.Bytes(),&list);e!=nil||w.Code!=200||list.Total!=2||len(list.Items)!=1||list.Items[0].TaskCount!=4{t.Fatalf("list %d %s %v",w.Code,w.Body.String(),e)}
   var groupID int64=1
   in:=manualInput{URL:fullSCCActualURL,Mode:"combined",Pedigree:&manualPage{Text:fullSCCSummary+fullSCCChart+fullSCCFooter},Finish:true}
   offspring:=&manualPage{Text:"Nom\tSexe\tNuméro LOF\nExample Puppy\tFemelle\t170000"}
   if !partial{in.Descendants=offspring}
   post:=func(want int)[]byte{
    t.Helper()
    r:=httptest.NewRequest("POST","/api/manual-queries/1/paste",strings.NewReader(string(jsonBytes(in))))
    r.SetPathValue("id",strconv.FormatInt(groupID,10));w:=httptest.NewRecorder();a.manualSubmit(w,r)
    if w.Code!=want{t.Fatalf("HTTP %d want %d: %s",w.Code,want,w.Body.String())}
    return w.Body.Bytes()
   }
   var p manualPreview
   if e:=json.Unmarshal(post(200),&p);e!=nil||len(p.Ancestors)!=14||(!partial&&len(p.Children)!=1){t.Fatalf("preview %+v %v",p,e)}
   in.Token=p.Token;post(200)
   var n int
   if e:=db.QueryRow("SELECT count(*) FROM jobs WHERE root_id=1 AND direction='up-offspring' AND depth>0").Scan(&n);e!=nil||n!=14{t.Fatalf("root1 ancestor followups %d %v",n,e)}
   if e:=db.QueryRow("SELECT count(*) FROM jobs WHERE root_id=2 AND direction='up' AND dog_id<>1").Scan(&n);e!=nil||n!=2{t.Fatalf("root2 ancestor followups %d %v",n,e)}
   if partial{
    if e:=db.QueryRow("SELECT count(*) FROM manual_queries WHERE source=$1 AND state='pending' AND direction='down'",sccSource).Scan(&n);e!=nil||n!=2{t.Fatalf("offspring tasks not retained %d %v",n,e)}
    // An old detail URL resolves to the remaining pending group.
    req:=httptest.NewRequest("GET","/api/manual-queries/1",nil);req.SetPathValue("id","1");w:=httptest.NewRecorder();a.manualDetail(w,req)
    var detail struct{Task manualQuery `json:"task"`}
    if e:=json.Unmarshal(w.Body.Bytes(),&detail);e!=nil||w.Code!=200||detail.Task.TaskCount!=2||detail.Task.ID==1{t.Fatalf("detail %d %s %v",w.Code,w.Body.String(),e)}
    groupID=detail.Task.ID
    in.Pedigree=nil;in.Descendants=offspring;in.Token=""
    if e:=json.Unmarshal(post(200),&p);e!=nil||len(p.Children)!=1{t.Fatalf("descendants preview %+v %v",p,e)}
    in.Token=p.Token;post(200)
   }
   if e:=db.QueryRow("SELECT count(*) FROM dogs WHERE sire_id=1").Scan(&n);e!=nil||n!=1{t.Fatalf("children %d %v",n,e)}
   if e:=db.QueryRow("SELECT count(*) FROM jobs WHERE root_id=1 AND direction='down' AND depth=1").Scan(&n);e!=nil||n!=1{t.Fatalf("root1 offspring followup %d %v",n,e)}
   if e:=db.QueryRow("SELECT count(*) FROM jobs WHERE root_id=2 AND direction='down' AND dog_id<>1").Scan(&n);e!=nil||n!=0{t.Fatalf("cancelled root scheduled %d %v",n,e)}
   if e:=db.QueryRow("SELECT count(*) FROM manual_queries WHERE source=$1 AND state='done'",sccSource).Scan(&n);e!=nil||n!=4{t.Fatalf("group not completed %d %v",n,e)}
   if e:=db.QueryRow("SELECT count(*) FROM manual_queries WHERE source=$1 AND state='pending'",afSource).Scan(&n);e!=nil||n!=1{t.Fatalf("different registry modified %d %v",n,e)}
   if e:=saveManualFailures(ctx,db,jobs[1],map[string]manualFailure{afSource:{reason:"HTTP 403"}});e!=nil{t.Fatal(e)}
   var dismissID int64
   if e:=db.QueryRow("SELECT min(id) FROM manual_queries WHERE source=$1 AND state='pending'",afSource).Scan(&dismissID);e!=nil{t.Fatal(e)}
   req=httptest.NewRequest("POST","/api/manual-queries/1/dismiss",strings.NewReader("{}"));req.SetPathValue("id",strconv.FormatInt(dismissID,10));w=httptest.NewRecorder();a.manualDismiss(w,req)
   if w.Code!=200{t.Fatalf("dismiss %d %s",w.Code,w.Body.String())}
   if e:=db.QueryRow("SELECT count(*) FROM manual_queries WHERE source=$1 AND state='dismissed'",afSource).Scan(&n);e!=nil||n!=2{t.Fatalf("group not dismissed %d %v",n,e)}

  })
 }
}
