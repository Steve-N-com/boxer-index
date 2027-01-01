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
const sccFixtureProfile = `<main><h1>Example Boxer</h1><p>Boxer</p><p>Sexe</p><p>Mâle</p><h4>Né(e) le</h4><p>07 septembre 2020</p><h4>Numéro LOF</h4><p>123456/23456</p><h4>Identifiant</h4><p>999999999999999</p><h4>Père : <a href="/chien/example-sire-1234568">Example Sire</a></h4><p>Numéro LOF : 100001/10001</p><h4>Mère: <a href="/lofselect/chien/example-dam-1234569">Example Dam</a></h4><p>Numéro LOF : 100002/10002</p><button>Pedigree</button><button role="tab" aria-controls="descendants" id="desc-tab">DESCENDANCE</button><section><a href="/lofselect/chien/unrelated-1234570">Unrelated grandparent</a></section><section id="descendants" role="tabpanel" hidden></section><script>document.getElementById("desc-tab").onclick=()=>{const p=document.getElementById("descendants");p.hidden=false;p.innerHTML='<p>2 descendants</p><table><tr><th>Nom</th><th>Race</th><th>Sexe</th><th>Numéro LOF</th></tr><tr><td><a href="/lofselect/chien/example-child-1234571">Example Child</a></td><td>Boxer</td><td>Femelle</td><td>123457</td></tr></table><button id="next-child">Suivant</button>';document.getElementById('next-child').onclick=()=>{p.innerHTML='<p>2 descendants</p><table><tr><th>Nom</th><th>Race</th><th>Sexe</th><th>Numéro LOF</th></tr><tr><td><a href="/lofselect/chien/example-child-1234572">Second Child</a></td><td>Boxer</td><td>Mâle</td><td>123458</td></tr></table>';};};</script></main>`
const sccFixtureResults = `<p>1 résultat</p><table><tr><th>Nom</th><th>Race</th><th>Numéro LOF</th><th>Sexe</th></tr><tr><td><a href="/lofselect/chien/example-boxer-1234567">Example Boxer</a></td><td>Boxer</td><td>123456/23456</td><td>Mâle</td></tr></table>`
const sccFixtureDescendants = `<p>2 descendants</p><table><tr><th>Nom</th><th>Sexe</th><th>Numéro LOF</th></tr><tr><td><a href="/lofselect/chien/example-child-1234571">Example Child</a></td><td>Femelle</td><td>123457</td></tr><tr><td>Second Child</td><td>Mâle</td><td>123458</td></tr></table>`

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
	for _,bad:=range []string{"https://www.centrale-canine.fr.evil.example/lofselect/chien/"+sccFixtureID,"https://www.centrale-canine.fr@evil.example/lofselect/chien/"+sccFixtureID,"/lofselect/chien/"+sccFixtureID+"?x=1","https://www.centrale-canine.fr:443/lofselect/chien/"+sccFixtureID,"https://www.centrale-canine.fr/lofselect/chien/1"}{
		if sccProfileID(bad,true)!=""{t.Fatal("unsafe or guessed profile link accepted: "+bad)}
	}
	if sccProfileID(sccOrigin+sccDogPath+sccFixtureID,false)!=sccFixtureID{t.Fatal("valid URL rejected")}
}
func TestCentraleCanineLOFSelectProfileURL(t *testing.T){
 const id="over-moon-con-tilia-6969155"
 const actual="https://www.centrale-canine.fr/lofselect/chien/"+id
 for _,valid:=range []string{actual,sccOrigin+sccLegacyDogPath+id}{
  if got:=sccProfileID(valid,false);got!=id{t.Fatalf("profile URL %q returned %q",valid,got)}
  if got,e:=manualURL(sccSource,valid);e!=nil||got!=actual{t.Fatalf("manual URL %q returned %q: %v",valid,got,e)}
 }
 for _,path:=range []string{sccDogPath+id,sccLegacyDogPath+id}{
  if got:=sccProfileID(path,true);got!=id{t.Fatalf("relative link %q returned %q",path,got)}
  if got:=sccProfileID(path,false);got!=""{t.Fatalf("relative input accepted: %q",path)}
 }
 for _,bad:=range []string{
  "http://www.centrale-canine.fr/lofselect/chien/"+id,
  "https://www.centrale-canine.fr.evil.example/lofselect/chien/"+id,
  "https://www.centrale-canine.fr@evil.example/lofselect/chien/"+id,
  "https://www.centrale-canine.fr:443/lofselect/chien/"+id,
  actual+"?redirect=x",actual+"#tab",actual+"/",actual+"/extra",
  sccOrigin+"/lofselect/chien/%2e%2e/"+id,sccOrigin+sccSearchPath,
  sccOrigin+"/lofselect/articles/"+id,
 }{
  if got:=sccProfileID(bad,false);got!=""{t.Fatalf("unsafe URL %q accepted as %q",bad,got)}
  if _,e:=manualURL(sccSource,bad);e==nil{t.Fatalf("invalid manual URL %q accepted",bad)}
 }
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
	for _,bad:=range []string{strings.Replace(sccFixtureResults,"1 résultat","2 résultats",1),sccFixtureResults+`<a rel="next">Suivant</a>`,strings.Replace(sccFixtureResults,"/lofselect/chien/example-boxer-1234567","https://outside.example/lofselect/chien/example-boxer-1234567",1)}{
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
	if rows[0].Record.Sire==nil||rows[0].Record.Sire.ID!=parent.ID||rows[0].Record.URL!=sccOrigin+"/lofselect/chien/example-child-1234571"||rows[1].Record.ID!="registration:lof:123458"||rows[1].Record.URL!=parent.URL{t.Fatalf("offspring provenance %+v",rows)}
	parent.Sex="F"
	rows,e=sccOffspring(sccDoc(t,sccFixtureDescendants),parent)
	if e!=nil||rows[0].Record.Dam==nil||rows[0].Record.Sire!=nil{t.Fatal("dam relationship not preserved")}
	if _,e=sccOffspring(sccDoc(t,strings.Replace(sccFixtureDescendants,"2 descendants","3 descendants",1)),parent);e==nil{t.Fatal("incomplete offspring list accepted")}
	if _,e=sccOffspring(sccDoc(t,strings.Replace(sccFixtureDescendants,"example-child-1234571",sccFixtureID,1)),parent);e==nil{t.Fatal("self offspring accepted")}
}
func TestCentraleCaninePagedOffspring(t *testing.T){
	parent,e:=sccProfile(sccDoc(t,sccFixtureProfile),sccFixtureID)
	if e!=nil{t.Fatal(e)}
	page:=sccDoc(t,`<p>2 descendants</p><table><tr><th>Nom</th><th>Sexe</th><th>Race</th></tr><tr><td><a href="/lofselect/chien/first-child-40">First Child</a></td><td>Femelle</td><td>Boxer</td></tr></table><button aria-label="Page suivante">Suivant</button>`)
	if _,e:=sccRows(page,true);e==nil{t.Fatal("incomplete page accepted as complete")}
	rows,e:=sccRowsPage(page,true,true)
	if e!=nil||len(rows)!=1||rows[0].ID!="first-child-40"||sccNextControl(page)==nil{t.Fatalf("page %+v %v",rows,e)}
	items,e:=sccOffspringRows(rows,parent)
	if e!=nil||len(items)!=1||items[0].Record.Sire.ID!=parent.ID{t.Fatalf("page offspring %+v %v",items,e)}
	if sccNextControl(sccDoc(t,`<button disabled>Suivant</button><li class="disabled"><a rel="next">Next</a></li>`))!=nil{t.Fatal("disabled paginator accepted")}
}
func TestCentraleCanineVerifyGroupedOffspring(t *testing.T){
	parent:=Record{Ref:Ref{ID:sccFixtureID,Name:"Example Boxer",Registry:"LOF",Registration:"123456/23456",Sex:"M"}}
	doc:=sccDoc(t,`<section><h2>Portée</h2><a href="/lofselect/chien/other-parent-40">Other parent</a><a href="/lofselect/chien/first-child-41">First Child</a><a href="/lofselect/chien/first-child-41">First Child</a><a href="https://outside.example/lofselect/chien/fake-42">Fake</a></section>`)
	ids:=sccDescendantCandidates(doc,parent.ID)
	if len(ids)!=2||ids[0]!="first-child-41"||ids[1]!="other-parent-40"{t.Fatalf("candidate links %+v",ids)}
	child:=Record{Ref:Ref{ID:"first-child-41",Name:"First Child",Sex:"F"},URL:sccOrigin+"/lofselect/chien/first-child-41",Sire:&Ref{ID:parent.ID,Name:parent.Name,Sex:"M"}}
	item,ok:=sccVerifiedChild(child,parent)
	if !ok||item.Record.Sire==nil||item.Record.Sire.ID!=parent.ID||item.Record.URL!=child.URL{t.Fatalf("verified child %+v %v",item,ok)}
	child.Sire=&Ref{Name:parent.Name,Sex:"M"}
	if _,ok:=sccVerifiedChild(child,parent);ok{t.Fatal("name-only relationship accepted")}
	child.Sire=&Ref{ID:"different-dog-12",Name:parent.Name,Sex:"M",Registry:"LOF",Registration:parent.Registration}
	if _,ok:=sccVerifiedChild(child,parent);ok{t.Fatal("different explicit parent ID accepted")}
	child.Sire=&Ref{Name:parent.Name,Sex:"M",Registry:"LOF",Registration:parent.Registration}
	if _,ok:=sccVerifiedChild(child,parent);!ok{t.Fatal("exact LOF relationship rejected")}
	child.Sire=nil
	child.Dam=&parent.Ref
	if _,ok:=sccVerifiedChild(child,parent);ok{t.Fatal("contradictory parent role accepted")}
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
	var grouped atomic.Bool
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.URL.Path=="/robots.txt"{w.Header().Set("Content-Type","text/plain");fmt.Fprint(w,"User-agent: *\n");return}
		w.Header().Set("Content-Type","text/html; charset=utf-8")
		switch r.URL.Path{
		case "/lofselect/recherche-chien":
			if r.URL.Query().Get("name")=="Example Boxer"{nameSearch.Add(1);fmt.Fprint(w,"<main>"+sccFixtureResults+"</main>");return}
			if r.URL.Query().Get("lof")=="123456/23456"{lofSearch.Add(1);fmt.Fprint(w,"<main>"+sccFixtureResults+"</main>");return}
			fmt.Fprint(w,`<main><button id="name-tab">Par son nom</button><button id="lof-tab">Par son identifiant</button><form id="name-form" method="get" action="/lofselect/recherche-chien"><label>Nom du chien <input name="name" type="text"></label><button type="submit">Rechercher</button></form><form id="lof-form" method="get" action="/lofselect/recherche-chien" hidden><label>Numéro LOF <input name="lof" type="text"></label><button type="submit">Rechercher</button></form><script>document.getElementById("name-tab").onclick=()=>{document.getElementById("name-form").hidden=false;document.getElementById("lof-form").hidden=true;};document.getElementById("lof-tab").onclick=()=>{document.getElementById("name-form").hidden=true;document.getElementById("lof-form").hidden=false;};</script></main>`)
		case sccDogPath+sccFixtureID:
			profiles.Add(1)
			if grouped.Load(){
				fmt.Fprint(w,strings.Split(sccFixtureProfile,"<script>")[0]+`<script>document.getElementById("desc-tab").onclick=()=>{const p=document.getElementById("descendants");p.hidden=false;p.innerHTML='<p>1 portée et 1 chiot</p><article><h3>Portée</h3><a href="/lofselect/chien/another-parent-12">Other Parent</a><a href="/lofselect/chien/grouped-child-13">Grouped Child</a></article>';};</script></main>`)
			}else{fmt.Fprint(w,sccFixtureProfile)}
		case "/lofselect/chien/grouped-child-13":
			fmt.Fprint(w,`<main><h1>Grouped Child</h1><p>Boxer</p><p>Sexe</p><p>Femelle</p><p>Numéro LOF : 123459</p><h4>Père : <a href="/lofselect/chien/example-boxer-1234567">Example Boxer</a></h4><p>Numéro LOF : 123456/23456</p><h4>Mère : <a href="/lofselect/chien/another-parent-12">Other Parent</a></h4><button>Pedigree</button></main>`)
		case "/lofselect/chien/another-parent-12":
			fmt.Fprint(w,`<main><h1>Other Parent</h1><p>Boxer</p><p>Sexe</p><p>Femelle</p><h4>Père : <a href="/lofselect/chien/unrelated-sire-14">Other Sire</a></h4><h4>Mère : <a href="/lofselect/chien/unrelated-dam-15">Other Dam</a></h4><button>Pedigree</button></main>`)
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
	if e!=nil||len(found)!=1||len(children[sccFixtureID])!=2{t.Fatalf("LOF lookup %+v %+v %v",found,children,e)}
	// Name-only fallback without descendants.
	found,e=s.lookup(ctx,Dog{Name:"Example Boxer"},nil,nil)
	if e!=nil||len(found)!=1{t.Fatalf("name lookup %+v %v",found,e)}
	// Previously linked parents/offspring use their actual profile IDs rather than searching again.
	found,e=s.lookup(ctx,d,map[string]map[string]bool{sccSource:{sccFixtureID:true}},nil)
	if e!=nil||len(found)!=1||nameSearch.Load()!=1||lofSearch.Load()!=1||profiles.Load()!=3{t.Fatalf("known lookup %+v %v calls %d %d %d",found,e,nameSearch.Load(),lofSearch.Load(),profiles.Load())}
	grouped.Store(true)
	children=map[string][]Sourced{}
	found,e=s.lookup(ctx,d,map[string]map[string]bool{sccSource:{sccFixtureID:true}},children)
	if e!=nil||len(found)!=1||len(children[sccFixtureID])!=1||children[sccFixtureID][0].Record.ID!="grouped-child-13"{t.Fatalf("grouped offspring %+v %+v %v",found,children,e)}
}
