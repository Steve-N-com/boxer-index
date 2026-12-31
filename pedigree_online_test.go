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

const poFixtureID = "example-boxer-AbCd1234"
const poFixtureProfile = `<h1>Example Boxer</h1><dl><dt>Breed:</dt><dd>Boxer</dd><dt>Registry Number:</dt><dd>NHSB 1234567</dd><dt>Date of Birth:</dt><dd>2020-01-01</dd><dt>Sex:</dt><dd>Male</dd><dt>Sire:</dt><dd><a href="/example-sire-ABCDEFG1/pedigree">Example Sire</a></dd><dt>Dam:</dt><dd><a href="/example-dam-ABCDEFG2/pedigree">Example Dam</a></dd></dl><a href="/example-boxer-AbCd1234/offspring">Offspring</a>`
const poFixtureResults = `<p>1 result</p><table><thead><tr><th>Name</th><th>Breed</th><th>Registry Number</th></tr></thead><tbody><tr><td><a href="/example-boxer-AbCd1234/pedigree">Example Boxer</a></td><td>Boxer</td><td>NHSB 1234567</td></tr></tbody></table>`
const poFixtureOffspring = `<p>1 offspring</p><table><tr><th>Name</th><th>Breed</th><th>Sex</th></tr><tr><td><a href="/example-child-ABCDEFG3/pedigree">Example Child</a></td><td>Boxer</td><td>Female</td></tr></table>`

func poDoc(t *testing.T,markup string)*html.Node{
	t.Helper()
	doc,e:=html.Parse(strings.NewReader(markup))
	if e!=nil{t.Fatal(e)}
	return doc
}
func TestPedigreeOnlineProfileAndOffspring(t *testing.T){
	doc:=poDoc(t,poFixtureProfile)
	r,e:=poProfile(doc,poFixtureID)
	if e!=nil{t.Fatal(e)}
	if r.Sire==nil||r.Dam==nil||r.Sire.ID!="example-sire-ABCDEFG1"||r.Dam.ID!="example-dam-ABCDEFG2"||r.Registration!="1234567"||r.URL!=pedigreeOnlineOrigin+"/"+poFixtureID+"/pedigree"{t.Fatalf("incorrect profile %+v",r)}
	path,e:=poOffspringPath(doc,r.ID)
	if e!=nil||path!="/"+r.ID+"/offspring"{t.Fatalf("offspring link %q %v",path,e)}
	children,e:=poOffspring(poDoc(t,poFixtureOffspring),r)
	if e!=nil||len(children)!=1||children[0].Record.Sire==nil||children[0].Record.Sire.ID!=r.ID||children[0].Record.URL!=pedigreeOnlineOrigin+"/example-child-ABCDEFG3/pedigree"{t.Fatalf("offspring %+v %v",children,e)}
	for _,bad:=range []string{strings.Replace(poFixtureProfile,"<dd>Boxer</dd>","<dd>Poodle</dd>",1),strings.Replace(poFixtureProfile,"<dt>Sire:</dt>","<dt>Grandfather:</dt>",1),strings.Replace(poFixtureProfile,"/example-sire-ABCDEFG1/pedigree","https://bad.example/example-sire-ABCDEFG1/pedigree",1)}{
		if _,e:=poProfile(poDoc(t,bad),poFixtureID);e==nil{t.Fatal("unrecognised or unsafe profile accepted")}
	}
}
func TestPedigreeOnlineSearchCandidates(t *testing.T){
	d:=Dog{Name:"Example Boxer",Registrations:[]Ref{{Registry:"NHSB",Registration:"1234567"}}}
	for _,reg:=range []bool{true,false}{
		found,e:=poCandidatesFromDoc(poDoc(t,poFixtureResults),d,reg)
		if e!=nil||len(found)!=1||found[poFixtureID].Registration!="1234567"{t.Fatalf("search result %v %v",found,e)}
	}
	for _,bad:=range []string{strings.Replace(poFixtureResults,"1 result","2 results",1),poFixtureResults+`<a rel="next" href="?page=2">Next</a>`,strings.Replace(poFixtureResults,"/example-boxer-AbCd1234/pedigree","https://outside.example/example-boxer-AbCd1234/pedigree",1)}{
		if _,e:=poCandidatesFromDoc(poDoc(t,bad),d,false);e==nil{t.Fatal("unexpected result accepted")}
	}
	d.Registrations[0].Registration="999"
	found,e:=poCandidatesFromDoc(poDoc(t,poFixtureResults),d,false)
	if e!=nil||len(found)!=0{t.Fatal("conflicting registration accepted")}
}
func TestPedigreeOnlineOptIn(t *testing.T){
	t.Setenv("PEDIGREE_ONLINE_AUTHORISED","true")
	settings,infos,e:=configureRegistries(nil,sourcePacing{},pedigreeOnlineSource)
	if e!=nil||len(settings)!=1||!infos[5].Enabled||settings[0].Gate.ID!=5{t.Fatalf("config %v %v %v",settings,infos,e)}
}

// Exercise the same existing isolated Chromium service using fictional markup,
// with no provider traffic. The fixture is a contract, not a live site capture.
func TestPedigreeOnlineBrowserRenderedSearch(t *testing.T){
	if os.Getenv("TEST_CHROMIUM")!="1"{t.Skip("requires isolated Chromium")}
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.URL.Path=="/robots.txt"{w.Header().Set("Content-Type","text/plain");fmt.Fprint(w,"User-agent: *\n");return}
		w.Header().Set("Content-Type","text/html")
		switch r.URL.Path{
		case "/directory":
			if r.URL.Query().Get("registration")=="NHSB 1234567"||r.URL.Query().Get("name")=="Example Boxer"{fmt.Fprint(w,poFixtureResults);return}
			fmt.Fprint(w,`<form method="get" action="/directory"><label>Registry Number<input type="text" name="registration"></label><label>Name<input type="text" name="name"></label><button type="submit">Search</button></form>`)
		case "/"+poFixtureID+"/pedigree":fmt.Fprint(w,poFixtureProfile)
		case "/"+poFixtureID+"/offspring":fmt.Fprint(w,poFixtureOffspring)
		default:http.NotFound(w,r)
		}
	}))
	defer server.Close()
	s:=&PublicRegistry{Info:RegistryInfo{ID:pedigreeOnlineSource},Origin:server.URL,Client:newConnector("","").Client,Gate:&sourceGate{Pacing:sourcePacing{Min:time.Millisecond,Max:time.Millisecond}}}
	ctx,cancel:=context.WithTimeout(context.Background(),90*time.Second)
	defer cancel()
	children:=map[string][]Sourced{}
	found,e:=s.poLookup(ctx,Dog{Name:"Example Boxer",Registrations:[]Ref{{Registry:"NHSB",Registration:"1234567"}}},nil,children)
	if e!=nil||len(found)!=1||len(children[poFixtureID])!=1{t.Fatalf("browser lookup %+v %+v %v",found,children,e)}
}

func TestPedigreeOnlineMultipleRegistrationQueries(t *testing.T) {
	d:=Dog{Name:"Fixture Boxer",Registrations:[]Ref{{Registry:"AKC",Registration:"123"},{Registry:"NHSB",Registration:"456"},{Registry:"LOF",Registration:"789"},{Registry:"LOE",Registration:"012"}}}
	q:=poQueries(d)
	if len(q)!=4||q[0].value!="AKC 123"||q[1].value!="NHSB 456"||q[2].value!="LOF 789"||q[3].registration||q[3].value!=d.Name{t.Fatalf("unexpected bounded query sequence: %+v",q)}
}
