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

// Fictional fixtures describing the documented user-facing fields, not a
// claimed capture of the live Working-Dog interface.
const wdFixtureID="123456/Example-Boxer"
const wdProfileFixture=`<main><h1>Example Boxer</h1><dl><dt>Breed</dt><dd>Boxer</dd><dt>Sex</dt><dd>Male</dd><dt>Date of birth</dt><dd>01.02.2020</dd><dt>Studbook number</dt><dd>VDH/BK 123456</dd><dt>2nd studbook number</dt><dd>LOF 654321</dd><dt>Colour</dt><dd>Fawn</dd><dt>Sire</dt><dd><a href="/dogs-details/111111/Example-Sire">Example Sire</a></dd><dt>Dam</dt><dd><a href="/dogs-details/222222/Example-Dam">Example Dam</a></dd><dt>Chip number</dt><dd>123456789012345</dd><dt>Owner</dt><dd>PERSON</dd></dl><button aria-controls="children" onclick="document.getElementById('children').hidden=false">Offspring</button><section id="children" hidden><p>1 offspring</p><table><thead><tr><th>Name</th><th>Breed</th><th>Sex</th><th>Date of birth</th><th>Studbook number</th></tr></thead><tbody><tr><td><a href="/dogs-details/333333/Example-Child">Example Child</a></td><td>Boxer</td><td>Female</td><td>2024-01-01</td><td>NHSB 3456789</td></tr></tbody></table></section></main>`
const wdResultsFixture=`<main><p>1 result</p><table><thead><tr><th>Name</th><th>Breed</th><th>Sex</th><th>Date of birth</th><th>Studbook number</th><th>2nd studbook number</th></tr></thead><tbody><tr><td><a href="/dogs-details/123456/Example-Boxer">Example Boxer</a></td><td>Boxer</td><td>Male</td><td>2020-02-01</td><td>VDH/BK 123456</td><td>LOF 654321</td></tr></tbody></table></main>`
func wdDoc(t *testing.T,markup string)*html.Node{
	t.Helper();doc,e:=html.Parse(strings.NewReader(markup));if e!=nil{t.Fatal(e)};return doc
}
func TestWorkingDogConfiguration(t *testing.T){
	t.Setenv("WORKING_DOG_AUTHORISED","false")
	if _,_,e:=configureRegistries(nil,sourcePacing{},wdSource);e==nil{t.Fatal("enabled without permission")}
	t.Setenv("WORKING_DOG_AUTHORISED","true")
	p:=sourcePacing{10*time.Second,20*time.Second}
	settings,info,e:=configureRegistries(nil,p,wdSource+","+wdSource)
	if e!=nil||len(settings)!=1||!info[19].Enabled||settings[0].Gate.ID!=15||settings[0].Gate.Pacing!=p||settings[0].Origin!=wdOrigin{t.Fatalf("%+v %v",settings,e)}
	for _,bad:=range []string{"http://en.working-dog.com/dogs-details/123/Example","https://working-dog.com.evil.test/dogs-details/123/Example","https://en.working-dog.com/dogs-details/123/Example?x=1","https://en.working-dog.com/dogs-details/123/../Example","https://en.working-dog.com/dogs-details/123/Example~second","https://evil@en.working-dog.com/dogs-details/123/Example"}{
		if wdPathID(bad,false)!=""{t.Fatalf("accepted %s",bad)}
	}
	if wdPathID("https://www.working-dog.com/dogs-details/"+wdFixtureID,false)!=wdFixtureID{t.Fatal("public profile URL rejected")}
}
func TestWorkingDogProfileAndRegistrationIdentity(t *testing.T){
	// In the real browser only the visible identity summary is parsed.
	doc:=wdDoc(t,strings.Split(wdProfileFixture,"<button")[0]+"</main>")
	records,e:=wdProfile(doc,wdFixtureID)
	if e!=nil||len(records)!=2{t.Fatalf("%+v %v",records,e)}
	a,b:=records[0],records[1]
	if a.Name!="Example Boxer"||a.Registry!="VDH/BK"||a.Registration!="123456"||a.DOB!="2020-02-01"||a.Sex!="M"||a.Sire==nil||a.Sire.ID!="111111/Example-Sire"||a.Dam==nil||a.Dam.ID!="222222/Example-Dam"||a.URL!=wdOrigin+wdDetails+wdFixtureID{t.Fatalf("%+v",a)}
	if b.Registry!="LOF"||b.Registration!="654321"||b.ID!=wdFixtureID+wdSecondSuffix||b.URL!=a.URL{t.Fatalf("%+v",b)}
	out:=string(jsonBytes(records));if strings.Contains(out,"PERSON")||strings.Contains(out,"123456789012345"){t.Fatal("unrelated personal data retained")}
	d:=Dog{Name:a.Name,Registrations:[]Ref{{Registry:"LOF",Registration:"654321"}}}
	if !wdProfileMatch(d,records,nil){t.Fatal("second registration did not match")}
	items:=[]Sourced{{Source:wdSource,Record:a},{Source:wdSource,Record:b}}
	got,ambiguous:=exactCandidates(d,items,nil)
	if ambiguous||len(got)!=2{t.Fatalf("dual registration: %+v %v",got,ambiguous)}
	d=Dog{Name:"Different spelling",Registrations:[]Ref{{Registry:"LOF",Registration:"654321"}}}
	got,ambiguous=exactCandidates(d,items,nil)
	if ambiguous||len(got)!=2{t.Fatalf("anchored alternate spelling: %+v %v",got,ambiguous)}
	d=Dog{Name:a.Name}
	got,ambiguous=exactCandidates(d,items,nil)
	if ambiguous||len(got)!=2{t.Fatalf("unique profile with two observations: %+v %v",got,ambiguous)}
	ids:=map[string]map[string]bool{wdSource:{"123456/Previous-Name":true}}
	if !matches(d,b.Ref,wdSource,ids){t.Fatal("stable numeric profile identity not matched")}
	if _,e=wdProfile(wdDoc(t,strings.ReplaceAll(wdProfileFixture,"<dd>Boxer</dd>","<dd>Poodle</dd>")),wdFixtureID);e==nil{t.Fatal("non-Boxer accepted")}
}
func TestWorkingDogSearchAndOffspring(t *testing.T){
	rows,e:=wdRows(wdDoc(t,wdResultsFixture),false)
	if e!=nil||len(rows)!=1{t.Fatalf("%+v %v",rows,e)}
	d:=Dog{Name:"Example Boxer",Registrations:[]Ref{{Registry:"LOF",Registration:"654321"}}}
	q:=wdQueries(d)
	if len(q)!=2||!q[0].registration||q[0].value!="LOF 654321"||q[1].registration{t.Fatalf("%+v",q)}
	candidates,e:=wdCandidates(rows,d,q[0])
	if e!=nil||len(candidates)!=1||candidates[0].ID!=wdFixtureID{t.Fatalf("%+v %v",candidates,e)}
	if _,e=wdRows(wdDoc(t,strings.Replace(wdResultsFixture,"1 result","2 results",1)),false);e==nil{t.Fatal("incomplete results accepted")}
	if _,e=wdRows(wdDoc(t,wdResultsFixture+`<a rel="next">Next</a>`),false);e==nil{t.Fatal("paginated results accepted")}
	doc:=wdDoc(t,wdProfileFixture)
	records,e:=wdProfile(doc,wdFixtureID);if e!=nil{t.Fatal(e)}
	panel:=elementID(doc,"children")
	children,e:=wdOffspring(panel,records[0])
	if e!=nil||len(children)!=1||children[0].Record.Sire==nil||children[0].Record.Sire.ID!=wdFixtureID||children[0].Record.Dam!=nil{t.Fatalf("%+v %v",children,e)}
	// A parent's own profile body is not an offspring listing, and a
	// search result lacking a counted Boxer table fails closed.
	if _,e=wdOffspring(wdDoc(t,`<main><a href="/dogs-details/333333/Example-Child">Recommended dog</a></main>`),records[0]);e==nil{t.Fatal("unlabelled offspring accepted")}
}

// Check robots denial before any Chromium access, even if permission was
// explicitly configured. This exercises the real shared HTTP pacing path.
func TestWorkingDogRobotsDenial(t *testing.T){
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.URL.Path=="/robots.txt"{fmt.Fprintln(w,"User-agent: *\nDisallow: /");return}
		t.Errorf("unexpected request %s",r.URL.Path)
	}))
	defer server.Close()
	s:=&PublicRegistry{Info:RegistryInfo{ID:wdSource},Origin:server.URL,Client:server.Client(),Gate:&sourceGate{Pacing:sourcePacing{time.Millisecond,time.Millisecond}}}
	if e:=s.ensureRobots(context.Background());e!=nil{t.Fatal(e)}
	b:=dutchBrowser{registry:s}
	if b.allowed(server.URL+wdDetails+wdFixtureID,"Document"){t.Fatal("robots denial ignored")}
}

// End-to-end Chromium test using only a local, fictional provider.
func TestWorkingDogBrowserRenderedSearch(t *testing.T){
	if os.Getenv("TEST_CHROMIUM")!="1"{t.Skip("set TEST_CHROMIUM=1 with Chromium service")}
	ctx,cancel:=context.WithTimeout(context.Background(),90*time.Second);defer cancel()
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		w.Header().Set("Content-Type","text/html; charset=utf-8")
		switch r.URL.Path{
		case "/robots.txt":w.Header().Set("Content-Type","text/plain");fmt.Fprintln(w,"User-agent: *")
		case "/":fmt.Fprint(w,`<main><a href="/search">Dog search</a></main>`)
		case "/search":fmt.Fprint(w,`<main><form action="/results"><label for="registration">Studbook number</label><input id="registration" name="q"><button type="submit">Search</button></form></main>`)
		case "/results":
			if r.URL.Query().Get("q")!="LOF 654321"{t.Errorf("wrong search query: %q",r.URL.Query().Get("q"))}
			fmt.Fprint(w,wdResultsFixture)
		case wdDetails+wdFixtureID:fmt.Fprint(w,wdProfileFixture)
		default:http.NotFound(w,r)
		}
	}))
	defer server.Close()
	s:=&PublicRegistry{Info:RegistryInfo{ID:wdSource},Origin:server.URL,Client:newConnector("","").Client,Gate:&sourceGate{Pacing:sourcePacing{time.Millisecond,time.Millisecond}}}
	d:=Dog{Name:"Example Boxer",Registrations:[]Ref{{Registry:"LOF",Registration:"654321"}}}
	children:=map[string][]Sourced{}
	found,e:=s.wdLookup(ctx,d,map[string]map[string]bool{},children)
	if e!=nil||len(found)!=2||len(children[wdFixtureID])!=1{t.Fatalf("found=%+v children=%+v error=%v",found,children,e)}
}

func TestWorkingDogStableIDDatabase(t *testing.T){
	db:=testDB(t);ctx:=context.Background()
	records,e:=wdProfile(wdDoc(t,wdProfileFixture),wdFixtureID);if e!=nil{t.Fatal(e)}
	tx,e:=db.BeginTx(ctx,nil);if e!=nil{t.Fatal(e)};defer tx.Rollback()
	// Resolve through the second national registration, then attach both
	// observations to the same canonical dog, including a changed slug.
	seed:=Ref{Name:records[0].Name,Registry:"LOF",Registration:"654321"}
	id,e:=resolve(ctx,tx,"",seed,0);if e!=nil{t.Fatal(e)}
	second,e:=storeRecord(ctx,tx,wdSource,records[1],id);if e!=nil||second!=id{t.Fatalf("secondary: %d %v",second,e)}
	first,e:=storeRecord(ctx,tx,wdSource,records[0],0);if e!=nil||first!=id{t.Fatalf("primary: %d %v",first,e)}
	renamed:=records[0];renamed.ID="123456/Renamed-Boxer";renamed.Registry="";renamed.Registration=""
	alias,e:=storeRecord(ctx,tx,wdSource,renamed,0);if e!=nil||alias!=id{t.Fatalf("slug alias: %d %v",alias,e)}
	d,e:=dogByID(ctx,tx,id);if e!=nil||len(d.Registrations)!=2{t.Fatalf("registrations: %+v %v",d,e)}
	var count int;if e=tx.QueryRowContext(ctx,"SELECT count(*) FROM dogs").Scan(&count);e!=nil||count!=1{t.Fatalf("dogs: %d %v",count,e)}
	if e=tx.Commit();e!=nil{t.Fatal(e)}
}
