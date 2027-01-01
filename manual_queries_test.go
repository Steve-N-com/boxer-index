package main

import (
 "context"
 "encoding/json"
 "net/http/httptest"
 "strings"
 "testing"
)

const manualSCCText="Example Boxer\nBoxer\nSexe\nMâle\nNé(e) le\n07 septembre 2020\nNuméro LOF\n123456/23456\nIdentifiant\n999999999999999\nPère : Example Sire\nNuméro LOF : 100001/10001\nMère: Example Dam\nNuméro LOF : 100002/10002\nPedigree\n"
func TestManualProfileAndOffspring(t *testing.T){
 task:=manualQuery{ID:1,JobID:1,Source:sccSource,Direction:"down"}
 dog:=Dog{Name:"Example Boxer",DOB:"2020-09-07",Sex:"M",Registrations:[]Ref{{Registry:"LOF",Registration:"123456/23456"}}}
 in:=manualInput{URL:sccOrigin+sccDogPath+sccFixtureID,Mode:"profile",Text:manualSCCText}
 p,e:=manualParse(task,dog,nil,in,true,-1)
 if e!=nil||len(p.Profiles)!=1||p.Profiles[0].Sire==nil||p.Profiles[0].Dam==nil||p.Profiles[0].Sire.Registration!="100001/10001"||p.Profiles[0].DOB!=dog.DOB{t.Fatalf("%+v %v",p,e)}
 if strings.Contains(string(jsonBytes(p)),"999999999999999"){t.Fatal("retained chip data")}
 for _,bad:=range []string{strings.Replace(manualSCCText,"123456/23456","222222/22222",1),strings.Replace(manualSCCText,"Boxer\nSexe","Poodle\nSexe",1),"Cloudflare challenge"}{
  in.Text=bad;if _,e=manualParse(task,dog,nil,in,true,-1);e==nil{t.Fatal("accepted invalid page")}
 }
 in.Text="Nom\tSexe\tNuméro LOF\nExample Child\tFemelle\t123457\nSecond Child\tMâle\t123458"
 in.Mode="offspring"
 if _,e=manualParse(task,dog,nil,in,true,-1);e==nil{t.Fatal("unverified parent URL accepted")}
 ids:=map[string]map[string]bool{sccSource:{sccFixtureID:true}}
 p,e=manualParse(task,dog,ids,in,true,-1)
 if e!=nil||len(p.Children)!=2||p.Children[0].Sire==nil||p.Children[0].Sire.ID!=sccFixtureID{t.Fatalf("%+v %v",p,e)}
 if _,e=manualParse(task,dog,ids,in,false,-1);e==nil{t.Fatal("offspring beyond depth accepted")}
 in.HTML=sccFixtureDescendants
 p,e=manualParse(task,dog,ids,in,true,-1)
 if e!=nil||len(p.Children)!=2{t.Fatalf("HTML %+v %v",p,e)}
}
func TestManualAFPlainText(t *testing.T){
 task:=manualQuery{Source:afSource,Direction:"up"}
 dog:=Dog{Name:"EXEMPLE DU PARC",Registrations:[]Ref{{Registry:"LOF",Registration:"123456"}}}
 in:=manualInput{URL:afOrigin+afLitters+"?type=portee",Mode:"listing",Text:"Portée cotée 3 pts\tNaissance le 02/12/2026\nEtalon\t(A) EXEMPLE DU PARC 123456 [AS0/PS0]\nPère de l'étalon\t...... Ancêtre du Bois\nMère de l'étalon\t...... Histoire du Parc\nLice\t(B) AUTRE CHIENNE 123457\nPère de la Lice\tInconnu\nMère de la Lice\tInconnu\nComposition portée\t4 Mâles\nTél. / mail\tprivate@example.invalid"}
 p,e:=manualParse(task,dog,nil,in,false,-1)
 if e!=nil||len(p.Profiles)!=1||p.Profiles[0].Sire==nil||p.Profiles[0].Sire.Name!="Ancêtre du Bois"||len(p.Children)!=0{t.Fatalf("%+v %v",p,e)}
 if strings.Contains(string(jsonBytes(p)),"private@example.invalid"){t.Fatal("retained unrelated content")}
 for _,bad:=range []string{"https://www.afboxer.com.evil.example/Chiots/affiche_portee.php?type=portee","https://www.afboxer.com/Chiots/affiche_portee.php?type=portee&redirect=x","https://www.afboxer.com@evil.example/Chiots/affiche_portee.php?type=portee"}{
  if _,e=manualURL(afSource,bad);e==nil{t.Fatal("accepted "+bad)}
 }
}
func TestManualTaskLifecycleIntegration(t *testing.T){
 db:=testDB(t);ctx:=context.Background()
 if _,e:=db.Exec(`INSERT INTO dogs(id,name,norm,dob,sex) VALUES(1,'Example Boxer','exampleboxer','2020-09-07','M');
 INSERT INTO registrations(registry,number,dog_id) VALUES('lof','12345623456',1);
 INSERT INTO roots(dog_id,run,offspring,offspring_limit) VALUES(1,1,true,2);
 INSERT INTO jobs(id,root_id,run,dog_id,direction,depth,state) VALUES(1,1,1,1,'down',0,'done');
 SELECT setval('dogs_id_seq',1);SELECT setval('jobs_id_seq',1);`);e!=nil{t.Fatal(e)}
 j:=Job{ID:1,RootID:1,Run:1,DogID:1,Direction:"down"}
 failures:=map[string]manualFailure{sccSource:{reason:"registry HTTP 403",links:[]string{sccOrigin+sccLegacyDogPath+sccFixtureID,sccOrigin+sccDogPath+sccFixtureID,sccOrigin+sccSearchPath}}}
 for i:=0;i<2;i++{if e:=saveManualFailures(ctx,db,j,failures);e!=nil{t.Fatal(e)}}
 task,e:=manualByID(ctx,db,1);if e!=nil||len(task.Links)!=2||task.Links[0]!=sccOrigin+sccDogPath+sccFixtureID||task.Links[1]!=sccOrigin+sccSearchPath{t.Fatalf("normalized task links %+v %v",task,e)}
 var n int
 if e:=db.QueryRow("SELECT count(*) FROM manual_queries").Scan(&n);e!=nil||n!=1{t.Fatalf("tasks %d %v",n,e)}
 if reason,skip,e:=pendingManual(ctx,db,j,sccSource);e!=nil||!skip||reason==""{t.Fatalf("pending %s %t %v",reason,skip,e)}
 // The periodic job cleanup must not delete pending manual tasks.
 if _,e:=db.Exec(`UPDATE roots SET run=2 WHERE dog_id=1;DELETE FROM jobs WHERE id=1;INSERT INTO jobs(id,root_id,run,dog_id,direction,depth,state) VALUES(2,1,2,1,'down',0,'done');SELECT setval('jobs_id_seq',2)`);e!=nil{t.Fatal(e)}
 j.ID,j.Run=2,2
 if e:=saveManualFailures(ctx,db,j,failures);e!=nil{t.Fatal(e)}
 if e:=db.QueryRow("SELECT count(*) FROM manual_queries WHERE job_id=2").Scan(&n);e!=nil||n!=1{t.Fatalf("task was not rebound %d %v",n,e)}
 a:=App{DB:db}
 post:=func(in manualInput,want int)[]byte{
  t.Helper()
  r:=httptest.NewRequest("POST","/api/manual-queries/1/paste",strings.NewReader(string(jsonBytes(in))))
  r.SetPathValue("id","1");w:=httptest.NewRecorder();a.manualSubmit(w,r)
  if w.Code!=want{t.Fatalf("HTTP %d want %d: %s",w.Code,want,w.Body.String())}
  return w.Body.Bytes()
 }
 in:=manualInput{URL:sccOrigin+sccDogPath+sccFixtureID,Mode:"profile",Text:manualSCCText}
 var p manualPreview
 if e:=json.Unmarshal(post(in,200),&p);e!=nil||p.Token==""{t.Fatalf("preview %+v %v",p,e)}
 if e:=db.QueryRow("SELECT count(*) FROM observations").Scan(&n);e!=nil||n!=0{t.Fatalf("preview changed database %d %v",n,e)}
 in.Token="invalid";post(in,409)
 in.Token=p.Token;post(in,200)
 in.Mode="offspring";in.Text="Nom\tSexe\tNuméro LOF\nExample Child\tFemelle\t123457";in.Token="";in.Finish=true
 if e:=json.Unmarshal(post(in,200),&p);e!=nil{t.Fatal(e)}
 in.Token=p.Token;post(in,200)
 if e:=db.QueryRow("SELECT count(*) FROM dogs WHERE sire_id=1").Scan(&n);e!=nil||n!=1{t.Fatalf("children %d %v",n,e)}
 var state string
 if e:=db.QueryRow("SELECT state FROM manual_queries WHERE id=1").Scan(&state);e!=nil||state!="done"{t.Fatalf("state %q %v",state,e)}
 if e:=db.QueryRow("SELECT count(*) FROM source_locations WHERE location=$1",sccOrigin+sccDogPath+sccFixtureID).Scan(&n);e!=nil||n<2{t.Fatalf("source links %d %v",n,e)}
 if e:=db.QueryRow("SELECT count(*) FROM jobs WHERE root_id=1 AND direction='down' AND depth=1").Scan(&n);e!=nil||n!=1{t.Fatalf("queued child %d %v",n,e)}
 post(in,409)
 if e:=saveManualFailures(ctx,db,j,failures);e!=nil{t.Fatal(e)}
 if e:=db.QueryRow("SELECT state FROM manual_queries WHERE id=1").Scan(&state);e!=nil||state!="done"{t.Fatalf("done task reopened: %v %v",state,e)}
}
