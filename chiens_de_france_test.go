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

// Fictional fixtures use the labels and central URL pattern observed on public
// pages. They do not contain real dogs' or breeders' personal information.
const cdfFixture = `<h1>Chien Boxer Example Boxer</h1><div>Sexe</div><div>Mâle</div><h2>Informations sur le chien</h2><ul><li>Couleur</li><li>Fauve</li><li>Né le 28/12/2021</li><li>Inscrit au Livre d'origine</li><li>LOF</li><li>N° d'origine</li><li>140627/20899</li></ul><h2>Propriétaire et producteur</h2><p>Ignored</p><h2>Les parents</h2><div>Père</div><a href="/chien/2"><img alt="Example Sire"></a><p>Example Sire</p><div>Grand père</div><a href="/chien/4">Grand Sire</a><div>Grand mère</div><a href="/chien/5">Grand Dam</a><a href="/chien/3">Mère Example Dam</a><div>Grand père</div><a href="/chien/6">Grand Sire Two</a><h2>Ses titres</h2><h2>Les autres chiens Boxer</h2><a href="/chien/7">An unrelated dog</a>`
const cdfSearchFixture = `<h2>Résultats de recherche</h2><p>2 résultats</p><a href="/chien/1">Boxer Example Boxer</a><a href="/chien/2">Poodle Example Boxer</a><h2>Les autres chiens Boxer</h2><a href="/chien/3">Boxer Example Boxer</a>`

func cdfDoc(t *testing.T,markup string)*html.Node{
	t.Helper()
	doc,e:=html.Parse(strings.NewReader(markup))
	if e!=nil{t.Fatal(e)}
	return doc
}
func TestChiensDeFranceProfileURL(t *testing.T){
	for _,u:=range []string{"https://www.chiens-de-france.com/chien/1","https://example.chiens-de-france.com/boxer/chien/1"}{
		if id:=cdfProfileID(u,false);id!="1"{t.Errorf("valid URL rejected: %s",u)}
	}
	for _,u:=range []string{"/chien/1","https://www.chiens-de-france.com.evil.example/chien/1","https://www.chiens-de-france.com@evil.example/chien/1","https://www.chiens-de-france.com:443/chien/1","https://example.chiens-de-france.com/poodle/chien/1","https://www.chiens-de-france.com/chien/1?x=y","http://www.chiens-de-france.com/chien/1","https://www.chiens-de-france.com/chiot/1"}{
		if id:=cdfProfileID(u,false);id!=""{t.Errorf("invalid URL accepted: %s",u)}
	}
}
func TestChiensDeFranceProfile(t *testing.T){
	r,e:=cdfProfile(cdfDoc(t,cdfFixture),"1")
	if e!=nil{t.Fatal(e)}
	if r.Registry!="LOF"||r.Registration!="140627/20899"||r.DOB!="2021-12-28"||r.Sex!="M"||r.Colour!="Fauve"||r.URL!=cdfOrigin+"/chien/1"||r.Sire==nil||r.Dam==nil||r.Sire.ID!="2"||r.Dam.ID!="3"{
		t.Fatalf("profile %+v",r)
	}
	noLink:=strings.Replace(cdfFixture,`<a href="/chien/2"><img alt="Example Sire"></a>`,"",1)
	r,e=cdfProfile(cdfDoc(t,noLink),"1")
	if e!=nil||r.Sire==nil||r.Sire.Name!="Example Sire"||r.Sire.ID!=""{t.Fatalf("explicit name-only parent %+v %v",r,e)}
	for _,bad:=range []string{strings.Replace(cdfFixture,"Chien Boxer","Chien Poodle",1),strings.Replace(cdfFixture,"<div>Père</div>","<div>Unknown role</div>",1)}{
		if _,e:=cdfProfile(cdfDoc(t,bad),"1");e==nil{t.Fatal("unrecognised profile accepted")}
	}
}
func TestChiensDeFranceSearch(t *testing.T){
	d:=Dog{Name:"Example Boxer"}
	found,e:=cdfSearchCandidates(cdfDoc(t,cdfSearchFixture),d)
	if e!=nil||len(found)!=1||!found["1"]{t.Fatalf("results %+v %v",found,e)}
	for _,bad:=range []string{strings.Replace(cdfSearchFixture,"2 résultats","3 résultats",1),strings.Replace(cdfSearchFixture,"Résultats de recherche","Recommended dogs",1),cdfSearchFixture+`<a rel="next">Next</a>`}{
		if _,e:=cdfSearchCandidates(cdfDoc(t,bad),d);e==nil{t.Fatal("unrecognised or incomplete result page accepted")}
	}
}
func TestChiensDeFranceLookup(t *testing.T){
	var paths []string
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		paths=append(paths,r.URL.Path)
		if r.URL.Path=="/robots.txt"{w.Header().Set("Content-Type","text/plain");fmt.Fprint(w,"User-agent: *\n");return}
		if r.URL.Path=="/chien/1"{w.Header().Set("Content-Type","text/html; charset=utf-8");fmt.Fprint(w,cdfFixture);return}
		http.NotFound(w,r)
	}))
	defer server.Close()
	s:=&PublicRegistry{Info:RegistryInfo{ID:cdfSource},Origin:server.URL,Client:newConnector("","").Client,Gate:&sourceGate{Pacing:sourcePacing{time.Millisecond,time.Millisecond}}}
	ids:=map[string]map[string]bool{cdfSource:{"1":true}}
	found,e:=s.lookup(context.Background(),Dog{Name:"Example Boxer"},ids,nil)
	if e!=nil||len(found)!=1||strings.Join(paths,",")!="/robots.txt,/chien/1"{t.Fatalf("lookup %+v %v %v",found,e,paths)}
	children:=map[string][]Sourced{}
	found,e=s.lookup(context.Background(),Dog{Name:"Example Boxer"},ids,children)
	if len(found)!=1||e==nil||len(children)!=0{t.Fatal("unverified offspring accepted")}
}
func TestChiensDeFranceAndLOFSelectConfig(t *testing.T){
	t.Setenv("CHIENS_DE_FRANCE_AUTHORISED","false")
	if _,_,e:=configureRegistries(nil,sourcePacing{},cdfSource);e==nil{t.Fatal("Chiens de France enabled without permission")}
	t.Setenv("CHIENS_DE_FRANCE_AUTHORISED","true")
	registries,info,e:=configureRegistries(nil,sourcePacing{},cdfSource)
	if e!=nil||len(registries)!=1||registries[0].Gate.ID!=6||!info[9].Enabled{t.Fatalf("config %+v %+v %v",registries,info,e)}
	t.Setenv("CENTRALE_CANINE_AUTHORISED","false")
	if _,_,e=configureRegistries(nil,sourcePacing{},"centrale-canine");e==nil{t.Fatal("LOF Select enabled without permission")}
	if info[10].ID!="centrale-canine"||info[10].Enabled{t.Fatal("missing LOF Select directory entry")}
}
func TestChiensDeFranceBrowserRenderedSearch(t *testing.T){
	if os.Getenv("TEST_CHROMIUM")!="1"{t.Skip("requires isolated Chromium")}
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.URL.Path=="/robots.txt"{w.Header().Set("Content-Type","text/plain");fmt.Fprint(w,"User-agent: *\n");return}
		w.Header().Set("Content-Type","text/html; charset=utf-8")
		switch r.URL.Path{
		case "/chiens":
			if r.URL.Query().Get("name")=="Example Boxer"{fmt.Fprint(w,cdfSearchFixture);return}
			fmt.Fprint(w,`<form method="get" action="/chiens"><label>Nom du chien <input name="name" type="text"></label><button type="submit">Chercher</button></form>`)
		case "/chien/1":fmt.Fprint(w,cdfFixture)
		default:http.NotFound(w,r)
		}
	}))
	defer server.Close()
	s:=&PublicRegistry{Info:RegistryInfo{ID:cdfSource},Origin:server.URL,Client:newConnector("","").Client,Gate:&sourceGate{Pacing:sourcePacing{time.Millisecond,time.Millisecond}}}
	ctx,cancel:=context.WithTimeout(context.Background(),90*time.Second)
	defer cancel()
	found,e:=s.lookup(ctx,Dog{Name:"Example Boxer"},nil,nil)
	if e!=nil||len(found)!=1||found[0].Record.ID!="1"{t.Fatalf("browser lookup %+v %v",found,e)}
}
