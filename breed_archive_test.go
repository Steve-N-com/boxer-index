package main

import (
 "context"
 "fmt"
 "net/http"
 "net/http/httptest"
 "os"
 "strings"
 "testing"
 "time"

 "golang.org/x/net/html"
)

// Fictional fixtures reflect the published English field/section labels.
// They are not downloaded archive pages or an assertion of the live DOM.
const baParentID="11111111-1111-4111-8111-111111111111/example-boxer"
const baSireID="22222222-2222-4222-8222-222222222222/example-sire"
const baDamID="33333333-3333-4333-8333-333333333333/example-dam"
const baChildID="44444444-4444-4444-8444-444444444444/example-child"
const baMateID="55555555-5555-4555-8555-555555555555/example-mate"
const baSiblingID="66666666-6666-4666-8666-666666666666/example-sibling"

func baDocument(t *testing.T,markup string)*html.Node{
 t.Helper();doc,e:=html.Parse(strings.NewReader(markup));if e!=nil{t.Fatal(e)};return doc
}
func baFixtureProfile(name,sex,birth,reg,sire,sireName,dam,damName,extra string)string{
 link:=func(id,name string)string{if id==""{return "Unknown"};return "<a href=\""+baPath(id)+"\">"+name+"</a>"}
 return fmt.Sprintf(`<main><h1>%s</h1><p>* %s, Netherlands</p><dl><dt>Registration number</dt><dd>%s</dd><dt>Sire</dt><dd>%s</dd><dt>Dam</dt><dd>%s</dd><dt>Sex</dt><dd>%s</dd><dt>Colour &amp; Colour marking</dt><dd>fawn, white markings</dd></dl>%s</main>`,name,birth,reg,link(sire,sireName),link(dam,damName),sex,extra)
}
func baParentFixture()string{
 extra:=fmt.Sprintf(`<section><h2>Siblings</h2><a href="%s">Sibling</a></section><section><h2>Matings and offspring</h2><p>Mating partners: 1, Offspring: 1 (0 Male / 1 Female)</p><a href="%s">Example Mate</a><p>12 Dec 2024</p><p>Litter size: 1</p><a href="%s">Example Child</a></section><section><h2>Pedigree</h2><a href="%s">Example Sire</a></section>`,baPath(baSiblingID),baPath(baMateID),baPath(baChildID),baPath(baSireID))
 return baFixtureProfile("Example Boxer","Male","25 April 2018","NHSB 1234567",baSireID,"Example Sire",baDamID,"Example Dam",extra)
}
func TestBreedArchiveProfileAndOffspring(t *testing.T){
 doc:=baDocument(t,baParentFixture())
 p,e:=baProfile(doc,baParentID)
 if e!=nil||p.Name!="Example Boxer"||p.Sex!="M"||p.DOB!="2018-04-25"||p.Registry!="NHSB"||p.Registration!="1234567"||p.Colour!="fawn, white markings"||p.Sire==nil||p.Sire.ID!=baSireID||p.Dam==nil||p.Dam.ID!=baDamID||p.URL!=baProfileURL(baParentID){t.Fatalf("profile %+v %v",p,e)}
 links,count,e:=baOffspringLinks(doc)
 if e!=nil||count!=1||len(links)!=2||links[0].ID!=baMateID||links[1].ID!=baChildID{t.Fatalf("links %+v count=%d err=%v",links,count,e)}
 child,e:=baProfile(baDocument(t,baFixtureProfile("Example Child","Female","12 December 2024","1234890",baParentID,"Example Boxer",baMateID,"Example Mate","")),baChildID)
 if e!=nil||!baIsChild(child,p)||child.Dam.ID!=baMateID||child.Registry!=""||child.Registration!=""{t.Fatalf("child %+v %v",child,e)}
 mate,e:=baProfile(baDocument(t,baFixtureProfile("Example Mate","Female","1 January 2020","",baSireID,"Example Sire",baDamID,"Example Dam","")),baMateID)
 if e!=nil||baIsChild(mate,p){t.Fatalf("mate misidentified %+v %v",mate,e)}
 child.Sire.ID="11111111-1111-4111-8111-111111111111/renamed-example"
 if !baIsChild(child,p){t.Fatal("renamed parent slug did not match")}
 unknown,e:=baProfile(baDocument(t,baFixtureProfile("Old Boxer","Male","1980","12345","","","","","")),baParentID)
 if e!=nil||unknown.DOB!=""||unknown.Registry!=""||unknown.Sire!=nil||unknown.Dam!=nil{t.Fatalf("unknown fields fabricated: %+v %v",unknown,e)}
 if _,e=baProfile(baDocument(t,"<main><h1>Sign in</h1></main>"),baParentID);e==nil{t.Fatal("login page treated as profile")}
}
func TestBreedArchiveURLSearchAndPermission(t *testing.T){
 if got:=baPathID(baProfileURL(baParentID),false);got!=baParentID{t.Fatalf("URL round trip %s",got)}
 for _,raw:=range []string{"https://other.example"+baPath(baParentID),"https://collie.breedarchive.com"+baPath(baParentID),baOrigin+"/animal/search",baProfileURL(baParentID)+"?x=1",baProfileURL(baParentID)+"#profile",baOrigin+"/animal/view/not-a-uuid",baPath(baParentID)}{
  if baPathID(raw,false)!=""{t.Fatalf("accepted unsafe or unsupported profile: %s",raw)}
 }
 markup:=fmt.Sprintf(`<main><h2>1 result</h2><a href="%s">Example Boxer</a><a href="/home/index">Home</a></main>`,baPath(baParentID))
 links,e:=baSearchRows(baDocument(t,markup));if e!=nil||len(links)!=1||links[0].ID!=baParentID{t.Fatalf("rows %+v %v",links,e)}
 if _,e=baSearchRows(baDocument(t,strings.Replace(markup,"1 result","2 results",1)));e==nil{t.Fatal("partial results accepted")}
 if _,e=baSearchRows(baDocument(t,"<h1>Sign in</h1>"));e==nil{t.Fatal("unknown page accepted")}
 t.Setenv("BREED_ARCHIVE_AUTHORISED","false")
 if _,_,e=configureRegistries(nil,sourcePacing{},baSource);e==nil{t.Fatal("unauthorised source enabled")}
 t.Setenv("BREED_ARCHIVE_AUTHORISED","true")
 settings,infos,e:=configureRegistries(nil,sourcePacing{},baSource)
 if e!=nil||len(settings)!=1||settings[0].Gate.ID!=17||settings[0].Origin!=baOrigin||!infos[3].Enabled||infos[3].TermsURL!=baTerms{t.Fatalf("config %+v %v",settings,e)}
}
func TestBreedArchiveStableIdentityIntegration(t *testing.T){
 db:=testDB(t);ctx:=context.Background()
 tx,e:=db.BeginTx(ctx,nil);if e!=nil{t.Fatal(e)};defer tx.Rollback()
 r,e:=baProfile(baDocument(t,baParentFixture()),baParentID);if e!=nil{t.Fatal(e)}
 id,e:=storeRecord(ctx,tx,baSource,r,0);if e!=nil{t.Fatal(e)}
 alias:=r;alias.ID=baStableID(r.ID)+"/renamed";alias.URL=baProfileURL(alias.ID);alias.Registry="";alias.Registration=""
 other,e:=storeRecord(ctx,tx,baSource,alias,0);if e!=nil||other!=id{t.Fatalf("renamed profile created duplicate dog: %d %d %v",id,other,e)}
 anchored,e:=reviewAnchor(ctx,tx,id,baSource,Ref{ID:baStableID(r.ID)+"/third-name",Name:r.Name})
 if e!=nil||!anchored{t.Fatalf("alias not anchored %t %v",anchored,e)}
 dog,e:=dogByID(ctx,tx,id);if e!=nil{t.Fatal(e)}
 known,e:=sourceIDs(ctx,tx,id);if e!=nil{t.Fatal(e)}
 if !matches(dog,Ref{ID:baStableID(r.ID)+"/third-name",Name:r.Name},baSource,known){t.Fatal("stable ID not matched")}
 if e=saveSourceLocations(ctx,tx,id,Sourced{Source:baSource,Record:r},"record");e!=nil{t.Fatal(e)}
 var n int
 if e=tx.QueryRowContext(ctx,"SELECT count(*) FROM source_locations WHERE dog_id=$1 AND location=$2",id,r.URL).Scan(&n);e!=nil||n!=1{t.Fatalf("source link count %d %v",n,e)}
}
func TestBreedArchiveBrowserRenderedSearch(t *testing.T){
 if os.Getenv("TEST_CHROMIUM")!="1"{t.Skip("set TEST_CHROMIUM=1 with Chromium service")}
 t.Setenv("BREED_ARCHIVE_AUTHORISED","true")
 ctx,cancel:=context.WithTimeout(context.Background(),90*time.Second);defer cancel()
 server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  w.Header().Set("Content-Type","text/html; charset=utf-8")
  switch r.URL.Path{
  case "/robots.txt":w.Header().Set("Content-Type","text/plain");fmt.Fprintln(w,"User-agent: *")
  case baHome:fmt.Fprint(w,`<main><a href="/animal/search">Browse the archive</a></main>`)
  case "/animal/search":fmt.Fprint(w,`<main><form action="/animal/results"><label for="registration">Registration number</label><input id="registration" name="registration"><label for="name">Dog name</label><input id="name" name="name"><button type="submit">Search</button></form></main>`)
  case "/animal/results":
   if r.URL.Query().Get("registration")!="1234567"&&r.URL.Query().Get("name")!="Example Boxer"{t.Errorf("unexpected query %s",r.URL.RawQuery)}
   fmt.Fprintf(w,`<main><h2>1 result</h2><a href="%s">Example Boxer</a></main>`,baPath(baParentID))
  case baPath(baParentID):fmt.Fprint(w,baParentFixture())
  case baPath(baMateID):fmt.Fprint(w,baFixtureProfile("Example Mate","Female","1 January 2020","",baSireID,"Example Sire",baDamID,"Example Dam",""))
  case baPath(baChildID):fmt.Fprint(w,baFixtureProfile("Example Child","Female","12 December 2024","",baParentID,"Example Boxer",baMateID,"Example Mate",""))
  default:http.NotFound(w,r)
  }
 }))
 defer server.Close()
 s:=&PublicRegistry{Info:RegistryInfo{ID:baSource},Origin:server.URL,Client:newConnector("","").Client,Gate:&sourceGate{Pacing:sourcePacing{time.Millisecond,time.Millisecond}}}
 d:=Dog{Name:"Example Boxer",Registrations:[]Ref{{Registry:"NHSB",Registration:"1234567"}}}
 children:=map[string][]Sourced{}
 found,e:=s.lookup(ctx,d,map[string]map[string]bool{},children)
 if e!=nil||len(found)!=1||len(children[baParentID])!=1||children[baParentID][0].Record.ID!=baChildID{t.Fatalf("found=%+v children=%+v err=%v",found,children,e)}
 // Name-only searches use the name field, and known UUID paths skip search.
 found,e=s.lookup(ctx,Dog{Name:"Example Boxer"},map[string]map[string]bool{},nil)
 if e!=nil||len(found)!=1{t.Fatalf("name search %+v %v",found,e)}
 found,e=s.lookup(ctx,d,map[string]map[string]bool{baSource:{baParentID:true}},nil)
 if e!=nil||len(found)!=1{t.Fatalf("known profile %+v %v",found,e)}
}
