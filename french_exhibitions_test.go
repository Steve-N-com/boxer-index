package main

import (
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

const testCediaURL = "https://www.cedia.fr/default.asp?Annee=2026&ChoixMenu=DetailRes&CodeExpoRes=7426&ID_raceRes=21111"
const testAFExpoURL = "https://www.afboxer.com/Catalogue/resultats.php?supok=225"
const testSCCExpoURL = "https://www.sccexpo.fr/fr-FR/Home/EcatalogSubject?catalogId=123&day=1&idMani=456"

func expoDoc(t *testing.T, markup string)*html.Node {
	t.Helper();doc,e:=html.Parse(strings.NewReader(markup));if e!=nil{t.Fatal(e)};return doc
}

func TestFrenchExhibitionConfiguration(t *testing.T){
	t.Setenv("CEDIA_AUTHORISED","false")
	if _,_,e:=configureRegistries(nil,sourcePacing{},cediaSource);e==nil{t.Fatal("enabled without permission")}
	t.Setenv("CEDIA_AUTHORISED","true")
	t.Setenv("AFBOXER_AUTHORISED","true")
	t.Setenv("SCC_EXPO_AUTHORISED","true")
	t.Setenv("CEDIA_CATALOGUES",testCediaURL)
	t.Setenv("AFBOXER_EXHIBITION_CATALOGUES",testAFExpoURL)
	t.Setenv("SCC_EXPO_CATALOGUES",testSCCExpoURL)
	p:=sourcePacing{10*time.Second,20*time.Second}
	settings,infos,e:=configureRegistries(nil,p,"afboxer,cedia,afboxer-exhibitions,scc-expo")
	if e!=nil || len(settings)!=4 || !infos[16].Enabled || !infos[17].Enabled || !infos[18].Enabled {t.Fatalf("config: %v %v",settings,e)}
	if settings[0].Gate.ID!=settings[2].Gate.ID || settings[1].Gate.ID!=13 || settings[3].Gate.ID!=14 || settings[3].Gate.Pacing!=p{t.Fatal("incorrect pacing gate")}
	for _,bad:=range []string{"http://www.cedia.fr/default.asp?ChoixMenu=DetailRes&CodeExpoRes=1&ID_raceRes=21111","https://www.cedia.fr.evil.test/default.asp?ChoixMenu=DetailRes&CodeExpoRes=1&ID_raceRes=21111","https://www.cedia.fr/default.asp?ChoixMenu=DetailRes&CodeExpoRes=1&ID_raceRes=21111&redirect=https://elsewhere.test","https://www.cedia.fr/default.asp?ChoixMenu=DetailRes&CodeExpoRes=1&ID_raceRes=123"}{
		if _,e:=exhibitionURL(cediaSource,bad);e==nil{t.Fatalf("accepted %s",bad)}
	}
	if _,e:=exhibitionURL(sccExpoSource,"https://www.sccexpo.fr/fr-FR/Home/Ecatalog?day=1&idMani=456");e!=nil{t.Fatal(e)}
}

func TestCediaShowRecords(t *testing.T){
	doc:=expoDoc(t,`<table><tr><td>BOXER Fauve</td><td>BABY MALE Juge M. SAMPLE</td></tr>
	<tr><td>2e TRES PROMETTEUR</td><td>1 - EXAMPLE BOXER<br>(ID:123456789012345 LOF:167092) EXAMPLE FATHER X EXAMPLE MOTHER<br>Né le 09/12/2025 - Prod. PERSON - Prop. PERSON</td></tr>
	<tr><td>JEUNE MALE Juge M. SAMPLE</td></tr><tr><td>1er</td><td>2 - FOREIGN BOXER (ID:999999999999999 LOI:ROI 25/12345) SIRE X DAM Né le 10/03/2025 - Prod. PERSON</td></tr></table>`)
	records,e:=cediaRecords(doc,testCediaURL)
	if e!=nil||len(records)!=2{t.Fatalf("%+v %v",records,e)}
	r:=records[0]
	if r.Name!="EXAMPLE BOXER"||r.Registration!="167092"||r.Registry!="LOF"||r.DOB!="2025-12-09"||r.Sex!="M"||r.Colour!="fawn"||r.Sire.Name!="EXAMPLE FATHER"||r.Dam.Name!="EXAMPLE MOTHER"||r.URL!=testCediaURL{t.Fatalf("%+v",r)}
	if records[1].Registry!="ROI"||records[1].Registration!="25/12345"{t.Fatalf("foreign registration: %+v",records[1])}
	if strings.Contains(string(jsonBytes(records)),"PERSON")||strings.Contains(string(jsonBytes(records)),"123456789012345"){t.Fatal("retained unrelated data")}
}
func TestAFHistoricalShowRecords(t *testing.T){
	doc:=expoDoc(t,`<table><tr><td colspan="5">Classe Baby Femelle Bringée (Sample)</td></tr>
	<tr><td rowspan="2">1 TP</td><td>EXAMPLE BOXER</td><td>LOF 167092</td><td>Identif. 123456789012345</td><td>naiss. 09/12/2025</td></tr>
	<tr><td colspan="3">EXAMPLE FATHER / EXAMPLE MOTHER</td><td>à PERSON</td></tr>
	<tr><td colspan="5">Classe Baby Mâle Fauve (Sample)</td></tr>
	<tr><td>2 TP</td><td>OTHER BOXER</td><td>en cours</td><td>Identif. 123456789012345</td><td>naiss. 10/12/2025</td></tr></table>`)
	records,e:=afExhibitionRecords(doc,testAFExpoURL)
	if e!=nil||len(records)!=2{t.Fatalf("%+v %v",records,e)}
	r:=records[0]
	if r.Sex!="F"||r.Colour!="brindle"||r.Sire==nil||r.Sire.Name!="EXAMPLE FATHER"||r.Dam.Name!="EXAMPLE MOTHER"||r.DOB!="2025-12-09"||records[1].Registration!=""||records[1].Sex!="M"{t.Fatalf("%+v",records)}
	if strings.Contains(string(jsonBytes(records)),"PERSON")||strings.Contains(string(jsonBytes(records)),"123456789012345"){t.Fatal("retained unrelated data")}
}
func TestSCCExpoRenderedProfile(t *testing.T){
	page:=expoRendered{Headings:[]string{"EXPOSITION NATIONALE","12 EXAMPLE BOXER (C)"},Text:"Numéro d'enregistrement\nLOF 123456\nPuce\n123456789012345\nSexe\nMâle\nRace\nBOXER FAUVE\nDate de naissance\n9 décembre 2025\nPère\nEXAMPLE FATHER\nMère\nEXAMPLE MOTHER\nPropriétaire\nPERSON"}
	r,e:=sccExpoProfile(page,testSCCExpoURL)
	if e!=nil||r.Name!="EXAMPLE BOXER"||r.Registry!="LOF"||r.Registration!="123456"||r.DOB!="2025-12-09"||r.Sire.Name!="EXAMPLE FATHER"||r.Dam.Name!="EXAMPLE MOTHER"{t.Fatalf("%+v %v",r,e)}
	page.Text=strings.ReplaceAll(page.Text,"BOXER FAUVE","POODLE")
	if _,e=sccExpoProfile(page,testSCCExpoURL);e==nil{t.Fatal("accepted other breed")}
}
func TestExhibitionSelectionAndOffspring(t *testing.T){
	parent:=Record{Ref:Ref{ID:"p",Name:"EXAMPLE FATHER",Registry:"LOF",Registration:"123456",Sex:"M",DOB:"2020-01-01"},URL:testAFExpoURL}
	verified:=Record{Ref:Ref{ID:"c",Name:"CHILD",DOB:"2025-01-01",Sex:"F"},Sire:&parent.Ref,URL:testAFExpoURL}
	unverified:=Record{Ref:Ref{ID:"u",Name:"OTHER CHILD",DOB:"2025-01-01",Sex:"M"},Sire:&Ref{Name:parent.Name,Sex:"M"},URL:testAFExpoURL}
	unrelated:=Record{Ref:Ref{ID:"x",Name:"UNRELATED",DOB:"2025-01-01",Sex:"F"},Sire:&Ref{Name:"ANOTHER FATHER",Sex:"M"},URL:testAFExpoURL}
	d:=Dog{Name:parent.Name,DOB:parent.DOB,Sex:"M",Registrations:[]Ref{parent.Ref}}
	children:=map[string][]Sourced{}
	all:=[]Record{parent,verified,unverified,unrelated}
	selected,e:=exhibitionSelect(afExhibitionSource,d,nil,all,children,true)
	if e!=nil||len(selected)<1||len(children[""])!=2{t.Fatalf("%+v %+v %v",selected,children,e)}
	for _,c:=range children[""] {
		if c.Record.ID=="u"&&matches(d,*c.Record.Sire,afExhibitionSource,nil){t.Fatal("name-only relationship treated as verified")}
		if c.Record.ID=="c"&&!matches(d,*c.Record.Sire,afExhibitionSource,nil){t.Fatal("explicit LOF not verified")}
	}
	children=map[string][]Sourced{}
	_,e=exhibitionSelect(afExhibitionSource,d,nil,[]Record{unverified},children,true)
	if e!=nil||len(children[""])!=1{t.Fatalf("parent absent from show: %v %v",children,e)}
	selected,e=exhibitionSelect(afExhibitionSource,d,nil,all,nil,true)
	if e!=nil||len(selected)<1{t.Fatalf("ancestor-only selection: %v %v",selected,e)}
}
func TestCediaCSV(t *testing.T){
	data:="Race;Nom du chien;LOF;Date de naissance;Sexe;Père;Mère;Propriétaire;Puce\nBoxer fauve;EXAMPLE DOG;123456;09/12/2025;Mâle;SIRE;DAM;PERSON;123456789012345\nCaniche;OTHER;654321;01/01/2025;Femelle;;;;"
	r,e:=parseCediaCSV(data)
	if e!=nil||len(r)!=1||r[0].Registry!="LOF"||r[0].Sire.Name!="SIRE"||r[0].DOB!="2025-12-09"||strings.Contains(string(jsonBytes(r)),"PERSON"){t.Fatalf("%+v %v",r,e)}
	if r,e=parseCediaCSV("id,name,registry,registration\n1,EXAMPLE,LOF,123456");e!=nil||len(r)!=1{t.Fatalf("standard format: %v %v",r,e)}
}
