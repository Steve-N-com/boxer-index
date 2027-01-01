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

// The URL is a synthetic profile ID; the clipboard fixture is the reported
// seven-puppy page with unrelated personal details and chips removed.
const teslaFixtureURL = "https://www.centrale-canine.fr/lofselect/chien/tesla-du-chene-feuillu-1234567"

func teslaDescendantsFixture(t *testing.T) string{
 t.Helper()
 b,e:=os.ReadFile("testdata/centrale-canine-tesla-descendants.txt");if e!=nil{t.Fatal(e)}
 return string(b)
}

func TestManualTeslaDescendantsMissingSex(t *testing.T){
 text:=teslaDescendantsFixture(t)
 task:=manualQuery{Source:sccSource,Direction:"manual"}
 dog:=Dog{Name:"Tesla du Chene Feuillu",DOB:"2022-02-08",Registrations:[]Ref{{Registry:"LOF",Registration:"160666/27541"}}}
 in:=manualInput{URL:teslaFixtureURL,Mode:"combined",Descendants:&manualPage{Text:text}}
 if _,e:=manualParse(task,dog,nil,in,true,-1);e==nil||!strings.Contains(e.Error(),"Select Male (sire) or Female (dam)"){t.Fatalf("missing sex: %v",e)}
 in.ParentSex="F"
 check:=func(p manualPreview,e error){
  t.Helper()
  if e!=nil||len(p.Children)!=7||len(p.Profiles)!=1||p.Profiles[0].Sex!="F"||len(p.Warnings)!=0{t.Fatalf("Tesla preview: %+v %v",p,e)}
  ids:=map[string]bool{}
  for _,r:=range p.Children{
   if r.DOB!="2024-12-12"||r.Dam==nil||r.Dam.Name!=dog.Name||r.Dam.Sex!="F"||r.Sire==nil||r.Sire.Name!="THOR DE LA POP D'ELO"||r.Sire.Sex!="M"||r.Sex!=""{t.Fatalf("puppy %+v",r)}
   if ids[r.ID]{t.Fatal("duplicate puppy")};ids[r.ID]=true
   if r.Name=="Vespa du Chene Feuillu"&&r.Registration!="165565/28132"{t.Fatalf("registration %+v",r)}
  }
  if strings.Contains(string(jsonBytes(p)),"[redacted]"){t.Fatal("retained unrelated private data")}
 }
 check(manualParse(task,dog,nil,in,true,-1))
 in.ParentSex=""
 in.Descendants.HTML=`<h1>Tesla du Chene Feuillu <img alt="Femelle"></h1><h1>Unrelated dog <img alt="Mâle"></h1>`
 check(manualParse(task,dog,nil,in,true,-1))
 in.ParentSex="M"
 if _,e:=manualParse(task,dog,nil,in,true,-1);e==nil||!strings.Contains(e.Error(),"sex disagrees"){t.Fatalf("contradictory copied sex: %v",e)}
 in.ParentSex="F";in.Descendants.HTML="";dog.Sex="M"
 if _,e:=manualParse(task,dog,nil,in,true,-1);e==nil{t.Fatal("contradictory indexed sex accepted")}
}

func TestManualTeslaDescendantsSave(t *testing.T){
 db:=testDB(t)
 if _,e:=db.Exec(`INSERT INTO dogs(id,name,norm,dob,sex) VALUES(1,'Tesla du Chene Feuillu','tesladuchenefeuillu','2022-02-08','');
 INSERT INTO registrations(registry,number,dog_id) VALUES('lof','16066627541',1);
 SELECT setval('dogs_id_seq',1);`);e!=nil{t.Fatal(e)}
 a:=App{DB:db}
 in:=manualInput{URL:teslaFixtureURL,Mode:"combined",ParentSex:"F",Descendants:&manualPage{Text:teslaDescendantsFixture(t)}}
 post:=func()[]byte{
  t.Helper()
  r:=httptest.NewRequest("POST","/api/dogs/1/manual?source=centrale-canine",strings.NewReader(string(jsonBytes(in))))
  r.SetPathValue("id","1");w:=httptest.NewRecorder();a.manualDogSubmit(w,r)
  if w.Code!=200{t.Fatalf("HTTP %d: %s",w.Code,w.Body.String())}
  return w.Body.Bytes()
 }
 for i:=0;i<2;i++{
  in.Token=""
  var p manualPreview
  if e:=json.Unmarshal(post(),&p);e!=nil||len(p.Children)!=7{t.Fatalf("preview %+v %v",p,e)}
  in.Token=p.Token;post()
  var count int
  if e:=db.QueryRow("SELECT count(*) FROM dogs").Scan(&count);e!=nil||count!=9{t.Fatalf("dogs %d %v",count,e)}
  if e:=db.QueryRow("SELECT count(*) FROM dogs c JOIN dogs s ON c.sire_id=s.id WHERE c.dam_id=1 AND c.dob='2024-12-12' AND s.name='THOR DE LA POP D''ELO'").Scan(&count);e!=nil||count!=7{t.Fatalf("puppies with both parents %d %v",count,e)}
  var sex string
  if e:=db.QueryRow("SELECT sex FROM dogs WHERE id=1").Scan(&sex);e!=nil||sex!="F"{t.Fatalf("selected dog sex %q %v",sex,e)}
 }
}
