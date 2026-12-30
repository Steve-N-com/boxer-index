package main

import (
	"context"
	"database/sql"
	"sync/atomic"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

// Fictional names and identifiers, with the published French row labels.
const afStudFixture = `<html><table><tr><td><img src="photo.jpg"></td><td></td><td>MCh. Exemple du Parc 123456 (5 ans)<br>Dysplasie A - AS0/PS0</td></tr></table></html>`
const afLitterFixture = `<html><table><tr><td>Portée cotée 3 pts</td><td>Naissance le 02/12/2026</td></tr>
<tr><td>Etalon</td><td>(A) EXEMPLE DU PARC 123456 [AS0/PS0] (Cot.4 pts)</td></tr>
<tr><td>Père de l'étalon</td><td>...... (B) Ancêtre du Bois AS0/PS0</td></tr>
<tr><td>Mère de l'étalon</td><td>...... Histoire du Parc</td></tr>
<tr><td>Lice</td><td>(B) AUTRE CHIENNE 123457 [AS0/PS0]</td></tr>
<tr><td>Père de la Lice</td><td>...... Inconnu</td></tr>
<tr><td>Mère de la Lice</td><td>...... Inconnu</td></tr>
<tr><td>N° identification de la Lice</td><td>999999999999999</td></tr>
<tr><td>Composition portée</td><td>4 Mâles</td></tr>
<tr><td>N° de portée SCC ou N° de SIRET</td><td>LOF-2026000000-2026-1</td></tr>
<tr><td>Eleveur / Affixe</td><td>Not dog data</td></tr>
<tr><td>Tél. / mail</td><td>private@example.invalid</td></tr>
</table></html>`
const afMatingFixture = `<html><table><tr><td>Saillies le 02/12/2026</td><td>Référence saillie 10</td></tr>
<tr><td>Etalon</td><td>(A) Enfant du Parc LOF 123458 [AS0/PS0]</td></tr>
<tr><td>Père de l'étalon</td><td>...... EXEMPLE DU PARC LOF 123456</td></tr>
<tr><td>Mère de l'étalon</td><td>...... Histoire du Bois</td></tr>
<tr><td>Lice</td><td>(B) ENFANT NON VERIFIE 123459 [AS0/PS0]</td></tr>
<tr><td>Père de la Lice</td><td>...... EXEMPLE DU PARC</td></tr>
<tr><td>Mère de la Lice</td><td>...... Histoire du Bois</td></tr>
</table></html>`

func afDoc(t *testing.T, data string) *html.Node {
	t.Helper()
	doc,e:=html.Parse(strings.NewReader(data))
	if e!=nil {t.Fatal(e)}
	return doc
}

func TestAFBoxerParsingAndSelection(t *testing.T) {
	studs,e:=afStudRecords(afDoc(t,afStudFixture),afOrigin+afStuds)
	if e!=nil || len(studs)!=1 || studs[0].Registration!="123456" || studs[0].Name!="Exemple du Parc" {t.Fatalf("studs=%+v err=%v",studs,e)}
	litters,e:=afLitterRecords(afDoc(t,afLitterFixture),afOrigin+afLitters+"?type=portee")
	if e!=nil || len(litters)!=2 || litters[0].Registration!="" || litters[0].Sire==nil || litters[0].Sire.Name!="Ancêtre du Bois" || litters[0].Dam==nil {t.Fatalf("litters=%+v err=%v",litters,e)}
	matings,e:=afLitterRecords(afDoc(t,afMatingFixture),afOrigin+afLitters+"?type=saillie")
	if e!=nil || len(matings)!=2 {t.Fatalf("matings=%+v err=%v",matings,e)}
	all:=append(append(studs,litters...),matings...)
	dog:=Dog{Name:"EXEMPLE DU PARC",Registrations:[]Ref{{Registry:"LOF",Registration:"123456"}}}
	children:=map[string][]Sourced{}
	found,e:=afSelect(dog,nil,all,children,true)
	if e!=nil || len(found)!=1 || found[0].Record.Sire==nil || found[0].Record.URL!=afOrigin+afLitters+"?type=portee" {t.Fatalf("found=%+v err=%v",found,e)}
	offspring:=children[found[0].Record.ID]
	if len(offspring)!=1 || offspring[0].Record.Registration!="123458" {t.Fatalf("offspring=%+v",offspring)}
	found,e=afSelect(Dog{Name:"Exemple du Parc"},nil,all,nil,true)
	if e!=nil || len(found)!=1 {t.Fatalf("name search=%+v err=%v",found,e)}
	found,e=afSelect(Dog{Name:"Autre chienne",Registrations:[]Ref{{Registry:"LOF",Registration:"123457"}}},nil,all,nil,true)
	if e!=nil || len(found)!=1 || found[0].Record.Registration!="123457" {t.Fatalf("corroborated bare number=%+v err=%v",found,e)}
	found,e=afSelect(Dog{Name:"Exemple du Parc",Registrations:[]Ref{{Registry:"LOF",Registration:"654321"}}},nil,all,nil,true)
	if e!=nil || len(found)!=0 {t.Fatalf("conflicting registration=%+v err=%v",found,e)}
	found,e=afSelect(Dog{Name:"Exemple du Parc"},nil,all,nil,false)
	if e!=nil || len(found)!=0 {t.Fatalf("incomplete name search=%+v err=%v",found,e)}
	if _,e=afLitterRecords(afDoc(t,"<html>login required</html>"),"");e==nil {t.Fatal("unrecognised page accepted")}
}

func TestAFBoxerParentOnlyEvidence(t *testing.T) {
	matings,e:=afLitterRecords(afDoc(t,afMatingFixture),afOrigin+afLitters+"?type=saillie")
	if e!=nil {t.Fatal(e)}
	children:=map[string][]Sourced{}
	found,e:=afSelect(Dog{Name:"Exemple du Parc",Registrations:[]Ref{{Registry:"LOF",Registration:"123456"}}},nil,matings,children,true)
	if e!=nil || len(found)!=1 || len(children[found[0].Record.ID])!=1 {t.Fatalf("parent-only evidence=%+v children=%+v err=%v",found,children,e)}
}

func TestAFBoxerConflictingParents(t *testing.T) {
	a:=*afRef("EXEMPLE DU PARC LOF 123456","M",false)
	records:=[]Record{{Ref:a,Sire:&Ref{Name:"Example A",Sex:"M"}},{Ref:a,Sire:&Ref{Name:"Example B",Sex:"M"}}}
	if _,e:=afSelect(Dog{Name:a.Name},nil,records,nil,true);e==nil {t.Fatal("accepted contradictory parentage")}
}

func TestAFBoxerConfigAndPacedLookup(t *testing.T) {
	t.Setenv("AFBOXER_AUTHORISED","false")
	if _,_,e:=configureRegistries(nil,sourcePacing{},afSource);e==nil {t.Fatal("enabled without permission")}
	t.Setenv("AFBOXER_AUTHORISED","true")
	pacing:=sourcePacing{time.Millisecond,time.Millisecond}
	registries,infos,e:=configureRegistries(nil,pacing,afSource+","+afSource)
	if e!=nil || len(registries)!=1 || registries[0].Gate.ID!=8 || !infos[11].Enabled {t.Fatalf("config=%+v err=%v",registries,e)}
	var requests atomic.Int32
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		requests.Add(1)
		if r.URL.Path=="/robots.txt" {
			w.Header().Set("Content-Type","text/plain")
			_,_=w.Write([]byte("User-agent: *\n"))
			return
		}
		if r.UserAgent()!=registryUA {t.Error("wrong user agent")}
		w.Header().Set("Content-Type","text/html; charset=utf-8")
		switch r.URL.RequestURI(){
		case afStuds: _,_=w.Write([]byte(afStudFixture))
		case afLitters+"?type=portee": _,_=w.Write([]byte(afLitterFixture))
		case afLitters+"?type=saillie": _,_=w.Write([]byte(afMatingFixture))
		default: w.WriteHeader(404)
		}
	}))
	defer server.Close()
	s:=registries[0]
	s.Origin=server.URL
	dog:=Dog{Name:"Exemple du Parc"}
	found,e:=s.lookup(context.Background(),dog,nil,nil)
	if e!=nil || len(found)!=1 || requests.Load()!=4 {t.Fatalf("lookup=%+v requests=%v err=%v",found,requests.Load(),e)}
	found,e=s.lookup(context.Background(),dog,nil,nil)
	if e!=nil || len(found)!=1 || requests.Load()!=4 {t.Fatalf("cache lookup=%+v requests=%v err=%v",found,requests.Load(),e)}
}

func TestAFBoxerRobotsDenied(t *testing.T) {
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.URL.Path!="/robots.txt" {t.Error("requested disallowed listing")}
		w.Header().Set("Content-Type","text/plain")
		_,_=w.Write([]byte("User-agent: *\nDisallow: /\n"))
	}))
	defer server.Close()
	s:=PublicRegistry{Info:RegistryInfo{ID:afSource},Origin:server.URL,Client:server.Client(),Gate:&sourceGate{Pacing:sourcePacing{time.Millisecond,time.Millisecond}}}
	if found,e:=s.lookup(context.Background(),Dog{Name:"Exemple du Parc"},nil,nil);e==nil || len(found)!=0 {t.Fatalf("robots bypass: %v %v",found,e)}
}

func TestAFBoxerWorkerIntegration(t *testing.T) {
	db:=testDB(t)
	ctx:=context.Background()
	server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.URL.Path=="/robots.txt" {
			w.Header().Set("Content-Type","text/plain")
			_,_=w.Write([]byte("User-agent: *\n"))
			return
		}
		w.Header().Set("Content-Type","text/html; charset=utf-8")
		switch r.URL.RequestURI(){
		case afStuds: _,_=w.Write([]byte(afStudFixture))
		case afLitters+"?type=portee": _,_=w.Write([]byte(afLitterFixture))
		case afLitters+"?type=saillie": _,_=w.Write([]byte(afMatingFixture))
		default: w.WriteHeader(404)
		}
	}))
	defer server.Close()
	s:=&PublicRegistry{Info:RegistryInfo{ID:afSource},Origin:server.URL,Client:server.Client(),Gate:&sourceGate{DB:db,ID:8,Pacing:sourcePacing{time.Millisecond,time.Millisecond}}}
	w:=Worker{DB:db,Registries:[]*PublicRegistry{s}}
	must:=func(e error){t.Helper();if e!=nil{t.Fatal(e)}}
	tx,e:=db.BeginTx(ctx,nil)
	must(e)
	id,e:=resolve(ctx,tx,"",Ref{Name:"Exemple du Parc",Registry:"LOF",Registration:"123456"},0)
	must(e)
	must(putRoot(ctx,tx,Root{DogID:id,Ancestors:true,AncestorLimit:1,Offspring:true,OffspringLimit:1,Enabled:true,RefreshHours:168}))
	must(startRun(ctx,tx,id))
	must(tx.Commit())
	for i:=0;i<15;i++ {
		j,e:=w.claim(ctx)
		if e==sql.ErrNoRows {break}
		must(e)
		must(w.process(ctx,j))
	}
	var count int
	must(db.QueryRow("SELECT count(*) FROM dogs").Scan(&count))
	if count!=4 {t.Fatalf("expected root, two parents, one verified child; got %d",count)}
	d,e:=dogByID(ctx,db,id)
	must(e)
	if d.SireID==nil || d.DamID==nil {t.Fatal("missing parent links")}
	must(db.QueryRow("SELECT count(*) FROM dogs WHERE sire_id=$1",id).Scan(&count))
	if count!=1 {t.Fatalf("expected one child, got %d",count)}
	locations,e:=dogSourceLocations(ctx,db,id)
	must(e)
	if len(locations)==0 {t.Fatal("missing provenance")}
}
