package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/html"
)

// Fictional fixtures reflect the publicly documented labels and URL paths.
// They are not captures of the live JavaScript interface.
const sccFixtureID = "example-boxer-1234567"
const sccFixtureProfile = `<main><h1>Example Boxer</h1><p>Boxer</p><p>Sexe</p><p>Mâle</p><h4>Né(e) le</h4><p>07 septembre 2020</p><h4>Numéro LOF</h4><p>123456/23456</p><h4>Identifiant</h4><p>999999999999999</p><h4>Père : <a href="/chien/example-sire-1234568">Example Sire</a></h4><p>Numéro LOF : 100001/10001</p><h4>Mère: <a href="/chien/example-dam-1234569">Example Dam</a></h4><p>Numéro LOF : 100002/10002</p><button>Pedigree</button><button role="tab" aria-controls="descendants" id="desc-tab">DESCENDANCE</button><section><a href="/chien/unrelated-1234570">Unrelated grandparent</a></section><section id="descendants" role="tabpanel" hidden></section><script>document.getElementById("desc-tab").onclick=()=>{const p=document.getElementById("descendants");p.hidden=false;p.innerHTML='<p>1 descendant</p><table><tr><th>Nom</th><th>Race</th><th>Sexe</th><th>Numéro LOF</th></tr><tr><td><a href="/chien/example-child-1234571">Example Child</a></td><td>Boxer</td><td>Femelle</td><td>123457</td></tr></table>';};</script></main>`
const sccFixtureResults = `<p>1 résultat</p><table><tr><th>Nom</th><th>Race</th><th>Numéro LOF</th><th>Sexe</th></tr><tr><td><a href="/chien/example-boxer-1234567">Example Boxer</a></td><td>Boxer</td><td>123456/23456</td><td>Mâle</td></tr></table>`
const sccFixtureDescendants = `<p>2 descendants</p><table><tr><th>Nom</th><th>Sexe</th><th>Numéro LOF</th></tr><tr><td><a href="/chien/example-child-1234571">Example Child</a></td><td>Femelle</td><td>123457</td></tr><tr><td>Second Child</td><td>Mâle</td><td>123458</td></tr></table>`

func sccDoc(t *testing.T,markup string)*html.Node{
	t.Helper();doc,e:=html.Parse(strings.NewReader(markup));if e!=nil{t.Fatal(e)};return doc
}
func TestCentraleCanineProfile(t *testing.T){
	r,e:=sccProfile(sccDoc(t,sccFixtureProfile),sccFixtureID)
	if e!=nil{t.Fatal(e)}
	if r.Name!="Example Boxer"||r.Registry!="LOF"||r.Registration!="123456/23456"||r.DOB!="2020-09-07"||r.Sex!="M"||r.URL!=sccOrigin+sccDogPath+sccFixtureID||r.Sire==nil||r.Dam==nil||r.Sire.ID!="example-sire-1234568"||r.Dam.ID!="example-dam-1234569"||r.Sire.Registration!="100001/10001"||r.Dam.Registration!="100002/10002"{t.Fatalf("profile %+v, sire %+v, dam %+v",r,r.Sire,r.Dam)}
	for _,bad:=range []string{strings.Replace(sccFixtureProfile,"<p>Boxer</p>","<p>Poodle</p>",1),strings.Replace(sccFixtureProfile,"Père :","Grand-père :",1)}{
		if _,e:=sccProfile(sccDoc(t,bad),sccFixtureID);e==nil{t.Fatal("unrecognised or non-Boxer profile accepted")}
	}
	for _,bad:=range []string{"https://www.centrale-canine.fr.evil.example/chien/"+sccFixtureID,"https://www.centrale-canine.fr@evil.example/chien/"+sccFixtureID,"/chien/"+sccFixtureID+"?x=1","https://www.centrale-canine.fr:443/chien/"+sccFixtureID,"https://www.centrale-canine.fr/chien/1"}{
		if sccProfileID(bad,true)!=""{t.Fatal("unsafe or guessed profile link accepted: "+bad)}
	}
	if sccProfileID(sccOrigin+sccDogPath+sccFixtureID,false)!=sccFixtureID{t.Fatal("valid URL rejected")}
}
func TestCentraleCanineQueriesAndSearch(t *testing.T){
	d:=Dog{Name:"Example Boxer",Registrations:[]Ref{{Registry:"LOF",Registration:"123456/23456"}}}
	queries:=sccQueries(d)
	if len(queries)!=2||!queries[0].registration||queries[0].value!="123456/23456"||queries[1].registration||queries[1].value!=d.Name{t.Fatalf("queries %+v",queries)}
	rows,e:=sccRows(sccDoc(t,sccFixtureResults),false)
	if e!=nil{t.Fatal(e)}
	for _,q:=range queries{
		candidates,e:=sccCandidates(rows,d,q)
		if e!=nil||len(candidates)!=1||candidates[sccFixtureID].Registration!="123456/23456"{t.Fatalf("candidates %+v %v",candidates,e)}
	}
	d.Registrations[0].Registration="98765"
	candidates,e:=sccCandidates(rows,d,queries[0])
	if e!=nil||len(candidates)!=0{t.Fatal("conflicting registration accepted")}
	for _,bad:=range []string{strings.Replace(sccFixtureResults,"1 résultat","2 résultats",1),sccFixtureResults+`<a rel="next">Suivant</a>`,strings.Replace(sccFixtureResults,"/chien/example-boxer-1234567","https://outside.example/chien/example-boxer-1234567",1)}{
		if _,e:=sccRows(sccDoc(t,bad),false);e==nil{t.Fatal("invalid/incomplete search result accepted")}
	}
	empty,e:=sccRows(sccDoc(t,"<p>Aucun résultat ne correspond à votre recherche</p>"),false)
	if e!=nil||len(empty)!=0{t.Fatalf("empty search: %v %v",empty,e)}
}
func TestCentraleCanineOffspring(t *testing.T){
	parent,e:=sccProfile(sccDoc(t,sccFixtureProfile),sccFixtureID)
	if e!=nil{t.Fatal(e)}
	rows,e:=sccOffspring(sccDoc(t,sccFixtureDescendants),parent)
	if e!=nil||len(rows)!=2{t.Fatalf("descendants %+v %v",rows,e)}
	if rows[0].Record.Sire==nil||rows[0].Record.Sire.ID!=parent.ID||rows[0].Record.URL!=sccOrigin+"/chien/example-child-1234571"||rows[1].Record.ID!="registration:lof:123458"||rows[1].Record.URL!=parent.URL{t.Fatalf("offspring provenance %+v",rows)}
	parent.Sex="F"
	rows,e=sccOffspring(sccDoc(t,sccFixtureDescendants),parent)
	if e!=nil||rows[0].Record.Dam==nil||rows[0].Record.Sire!=nil{t.Fatal("dam relationship not preserved")}
	if _,e=sccOffspring(sccDoc(t,strings.Replace(sccFixtureDescendants,"2 descendants","3 descendants",1)),parent);e==nil{t.Fatal("incomplete offspring list accepted")}
	if _,e=sccOffspring(sccDoc(t,strings.Replace(sccFixtureDescendants,"example-child-1234571",sccFixtureID,1)),parent);e==nil{t.Fatal("self offspring accepted")}
}
func TestCentraleCanineOptIn(t *testing.T){
	t.Setenv("CENTRALE_CANINE_AUTHORISED","false")
	if _,_,e:=configureRegistries(nil,sourcePacing{},sccSource);e==nil{t.Fatal("LOF Select enabled without permission")}
	t.Setenv("CENTRALE_CANINE_AUTHORISED","true")
	settings,infos,e:=configureRegistries(nil,sourcePacing{},sccSource)
	if e!=nil||len(settings)!=1||!infos[10].Enabled||settings[0].Gate.ID!=7||settings[0].Origin!=sccOrigin{t.Fatalf("config %+v %+v %v",settings,infos,e)}
}
func TestCentraleCanineBrowserRenderedSearch(t *testing.T){
	if os.Getenv("TEST_CHROMIUM")!="1"{t.Skip("requires isolated Chromium")}
	var nameSearch,lofSearch,profiles atomic.Int32
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.URL.Path=="/robots.txt"{w.Header().Set("Content-Type","text/plain");fmt.Fprint(w,"User-agent: *\n");return}
		w.Header().Set("Content-Type","text/html; charset=utf-8")
		switch r.URL.Path{
		case "/lofselect/recherche-chien":
			if r.URL.Query().Get("name")=="Example Boxer"{nameSearch.Add(1);fmt.Fprint(w,"<main>"+sccFixtureResults+"</main>");return}
			if r.URL.Query().Get("lof")=="123456/23456"{lofSearch.Add(1);fmt.Fprint(w,"<main>"+sccFixtureResults+"</main>");return}
			fmt.Fprint(w,`<main><button id="name-tab">Par son nom</button><button id="lof-tab">Par son identifiant</button><form id="name-form" method="get" action="/lofselect/recherche-chien"><label>Nom du chien <input name="name" type="text"></label><button type="submit">Rechercher</button></form><form id="lof-form" method="get" action="/lofselect/recherche-chien" hidden><label>Numéro LOF <input name="lof" type="text"></label><button type="submit">Rechercher</button></form><script>document.getElementById("name-tab").onclick=()=>{document.getElementById("name-form").hidden=false;document.getElementById("lof-form").hidden=true;};document.getElementById("lof-tab").onclick=()=>{document.getElementById("name-form").hidden=true;document.getElementById("lof-form").hidden=false;};</script></main>`)
		case sccDogPath+sccFixtureID:profiles.Add(1);fmt.Fprint(w,sccFixtureProfile)
		default:http.NotFound(w,r)
		}
	}))
	defer server.Close()
	s:=&PublicRegistry{Info:RegistryInfo{ID:sccSource},Origin:server.URL,Client:newConnector("","").Client,Gate:&sourceGate{Pacing:sourcePacing{time.Millisecond,time.Millisecond}}}
	ctx,cancel:=context.WithTimeout(context.Background(),150*time.Second);defer cancel()
	// LOF first; explicit downward indexing requests the selected tab.
	d:=Dog{Name:"Example Boxer",Registrations:[]Ref{{Registry:"LOF",Registration:"123456/23456"}}}
	children:=map[string][]Sourced{}
	found,e:=s.lookup(ctx,d,nil,children)
	if e!=nil||len(found)!=1||len(children[sccFixtureID])!=1{t.Fatalf("LOF lookup %+v %+v %v",found,children,e)}
	// Name-only fallback without descendants.
	found,e=s.lookup(ctx,Dog{Name:"Example Boxer"},nil,nil)
	if e!=nil||len(found)!=1{t.Fatalf("name lookup %+v %v",found,e)}
	// Previously linked parents/offspring use their actual profile IDs rather than searching again.
	found,e=s.lookup(ctx,d,map[string]map[string]bool{sccSource:{sccFixtureID:true}},nil)
	if e!=nil||len(found)!=1||nameSearch.Load()!=1||lofSearch.Load()!=1||profiles.Load()!=3{t.Fatalf("known lookup %+v %v calls %d %d %d",found,e,nameSearch.Load(),lofSearch.Load(),profiles.Load())}
}
