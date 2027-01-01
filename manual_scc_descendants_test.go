package main

import (
 "context"
 "encoding/json"
 "net/http/httptest"
 "os"
 "strings"
 "testing"
)

func copiedSCCDescendants(t *testing.T) string {
 t.Helper()
 b,e:=os.ReadFile("testdata/centrale-canine-descendants.txt");if e!=nil{t.Fatal(e)}
 return string(b)
}

func TestManualSCCDescendantCards(t *testing.T){
 text:=copiedSCCDescendants(t)
 task:=manualQuery{Source:sccSource,Direction:"down"}
 dog:=fullSCCDog()
 in:=manualInput{URL:fullSCCActualURL,Mode:"offspring",Text:text}
 p,e:=manualParse(task,dog,nil,in,true,0)
 if e!=nil{t.Fatal(e)}
 if len(p.Profiles)!=1||len(p.Children)!=51{t.Fatalf("profiles %d children %d",len(p.Profiles),len(p.Children))}
 if len(p.Warnings)!=2||!strings.Contains(strings.Join(p.Warnings," "),"51 of 110")||!strings.Contains(strings.Join(p.Warnings," "),"2021-04-22"){t.Fatalf("warnings %+v",p.Warnings)}
 children:=map[string]Record{}
 known,ambiguous:=0,0
 for _,r:=range p.Children{
  children[r.Name]=r
  if r.Sire==nil||r.Sire.Name!=dog.Name||r.URL!=fullSCCActualURL||r.DOB==""||registrationKey(r.Ref)==""{t.Fatalf("invalid record %+v",r)}
  if r.Dam!=nil{known++}else if r.DOB=="2021-04-22"{ambiguous++}else{t.Fatalf("missing dam for %s",r.Name)}
 }
 if known!=38||ambiguous!=13{t.Fatalf("known %d ambiguous %d",known,ambiguous)}
 tesla:=children["Tesla du Chene Feuillu"]
 triumph:=children["Triumph du Chene Feuillu"]
 if tesla.Registration!="160666/27541"||tesla.DOB!="2022-02-08"||tesla.Colour!="Fauve"||tesla.Dam==nil||tesla.Dam.Name!="MASSILIA DU CHENE FEUILLU"||tesla.Dam.Sex!="F"||triumph.Dam==nil||triumph.Dam.ID!=tesla.Dam.ID{t.Fatalf("Tesla %+v dam %+v; Triumph %+v",tesla,tesla.Dam,triumph)}
 if strings.Contains(string(jsonBytes(p)),"[redacted]"){t.Fatal("retained chip data")}
 if _,ok:=children["MASSILIA DU CHENE FEUILLU"];ok{t.Fatal("mating partner was indexed as a puppy")}
 // A second litter on Tesla's date must suppress both mate assignments.
 in.Text=strings.Replace(text,"03/06/2022\nOPALE","08/02/2022\nOPALE",1)
 p,e=manualParse(task,dog,nil,in,true,0)
 if e!=nil{t.Fatal(e)}
 for _,r:=range p.Children{if r.DOB=="2022-02-08"&&r.Dam!=nil{t.Fatal("ambiguous litter assigned a dam")}}
 // A malformed date is not mistaken for another valid puppy.
 in.Text=strings.Replace(text,"Né(e) le 08 février 2022","Né(e) le 30 février 2022",1)
 if _,err:=manualParse(task,dog,nil,in,true,0);err==nil{t.Fatal("invalid puppy date accepted")}
 // Incomplete or absent health table does not prevent the known-parent links.
 in.Text=strings.Split(text,"Bilan de santé des descendants")[0]
 p,e=manualParse(task,dog,nil,in,true,0)
 if e!=nil||len(p.Children)!=51{t.Fatalf("missing health table: %d %v",len(p.Children),e)}
 for _,r:=range p.Children{if r.Dam!=nil{t.Fatal("mate invented without health evidence")}}
 in.Text=text
 dog.Sex="F"
 p,e=manualParse(task,dog,nil,in,true,0)
 if e!=nil{t.Fatal(e)}
 for _,r:=range p.Children{if r.Name=="Tesla du Chene Feuillu"&&(r.Dam==nil||r.Dam.Name!=dog.Name||r.Sire==nil||r.Sire.Name!="MASSILIA DU CHENE FEUILLU"||r.Sire.Sex!="M"){t.Fatalf("female root role %+v",r)}}
}

func TestSCCClipboardFrenchDates(t *testing.T){
 for i,month:=range []string{"janvier","février","mars","avril","mai","juin","juillet","août","septembre","octobre","novembre","décembre"}{
  numeric:=[]string{"01","02","03","04","05","06","07","08","09","10","11","12"}[i]
  if got:=sccDate("1er "+month+" 2022");got!="2022-"+numeric+"-01"{t.Fatalf("month %s: %s",month,got)}
 }
 if got:=sccDate("08/02/2022");got!="2022-02-08"{t.Fatalf("numeric date %s",got)}
 if sccDate("31 février 2022")!=""{t.Fatal("invalid calendar date accepted")}
}

func TestManualSCCDescendantCardsSave(t *testing.T){
 db:=testDB(t);ctx:=context.Background()
 if _,e:=db.Exec(`INSERT INTO dogs(id,name,norm,dob,sex) VALUES(1,'Over The Moon Con Tilia','overthemooncontilia','2018-04-25','M');
 INSERT INTO registrations(registry,number,dog_id) VALUES('lof','15335822256',1);
 INSERT INTO roots(dog_id,run,offspring,offspring_limit) VALUES(1,1,true,2);
 INSERT INTO jobs(id,root_id,run,dog_id,direction,depth,state) VALUES(1,1,1,1,'down',0,'done');
 SELECT setval('dogs_id_seq',1);SELECT setval('jobs_id_seq',1);`);e!=nil{t.Fatal(e)}
 j:=Job{ID:1,RootID:1,Run:1,DogID:1,Direction:"down"}
 if e:=saveManualFailures(ctx,db,j,map[string]manualFailure{sccSource:{reason:"HTTP 403"}});e!=nil{t.Fatal(e)}
 a:=App{DB:db}
 in:=manualInput{URL:fullSCCActualURL,Mode:"offspring",Text:copiedSCCDescendants(t)}
 post:=func()[]byte{
  t.Helper()
  r:=httptest.NewRequest("POST","/api/manual-queries/1/paste",strings.NewReader(string(jsonBytes(in))))
  r.SetPathValue("id","1");w:=httptest.NewRecorder();a.manualSubmit(w,r)
  if w.Code!=200{t.Fatalf("HTTP %d: %s",w.Code,w.Body.String())}
  return w.Body.Bytes()
 }
 var p manualPreview
 for pass:=0;pass<2;pass++{
  in.Token=""
  if e:=json.Unmarshal(post(),&p);e!=nil||len(p.Children)!=51{t.Fatalf("preview %d %v",len(p.Children),e)}
  in.Token=p.Token;post()
  var n int
  if e:=db.QueryRow("SELECT count(*) FROM dogs").Scan(&n);e!=nil||n!=60{t.Fatalf("canonical dogs %d %v",n,e)}
  if e:=db.QueryRow("SELECT count(*) FROM dogs WHERE sire_id=1").Scan(&n);e!=nil||n!=51{t.Fatalf("offspring %d %v",n,e)}
  if e:=db.QueryRow("SELECT count(*) FROM dogs WHERE sire_id=1 AND dam_id IS NOT NULL").Scan(&n);e!=nil||n!=38{t.Fatalf("both parents %d %v",n,e)}
  if e:=db.QueryRow("SELECT count(*) FROM dogs c JOIN dogs m ON c.dam_id=m.id WHERE c.name IN ('Tesla du Chene Feuillu','Triumph du Chene Feuillu') AND c.dob='2022-02-08' AND m.name='MASSILIA DU CHENE FEUILLU' AND c.sire_id=1").Scan(&n);e!=nil||n!=2{t.Fatalf("Tesla and Triumph relationships %d %v",n,e)}
  if e:=db.QueryRow("SELECT count(DISTINCT dog_id) FROM source_locations WHERE location=$1",fullSCCActualURL).Scan(&n);e!=nil||n!=60{t.Fatalf("dog source URLs %d %v",n,e)}
 }
}
