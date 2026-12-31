package main

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func regionalFixture(t *testing.T,s string)*html.Node{
	t.Helper()
	doc,e:=html.Parse(strings.NewReader(s));if e!=nil{t.Fatal(e)}
	return doc
}

func TestIBCStudCatalogue(t *testing.T){
	doc:=regionalFixture(t,`<h1>IBC Deckrüdenkatalog</h1>
	<div class="ce_text"><h2>Fixture von Meadow</h2><figure><a href="fixture-von-meadow.html"><img></a></figure>
	<p>ZB-Nr: VDH/DBZB 123456<br>V: Fixture Sire<br>M: Fixture Dam<br>WT: 26. August 2020</p></div>`)
	r,e:=ibcStudRecords(doc)
	if e!=nil||len(r)!=1{t.Fatalf("records=%v error=%v",r,e)}
	if r[0].Registry!="DZB"||r[0].Registration!="123456"||r[0].DOB!="2020-08-26"||r[0].Sire.Name!="Fixture Sire"||r[0].Dam.Name!="Fixture Dam"||r[0].URL!=ibcOrigin+"/fixture-von-meadow.html"{t.Fatalf("bad record: %+v",r[0])}
	d:=Dog{Name:"Fixture von Meadow",Registrations:[]Ref{{Registry:"DZB",Registration:"123456"}}}
	found,e:=regionalSelect(ibcSource,d,nil,r,true);if e!=nil||len(found)!=1{t.Fatalf("selection %v %v",found,e)}
	var bare Ref;regionalRegistration(&bare,"123456");if bare.Registration!=""{t.Fatal("bare number assumed to be registry")}
	if p:=regionalPath("https://example.invalid/fixture.html",ibcOrigin,ibcProfilePath);p!=""{t.Fatal("cross-origin profile accepted")}
}
func TestIBCLitterDoesNotInventPuppies(t *testing.T){
	doc:=regionalFixture(t,`<h1>Welpenofferten im IBC e.V.</h1><p>V: Fixture Sire (IBC)<br>M: Fixture Dam (BK)<br>Wurftag: 1.1.2026<br>Wurfstärke: 4/6</p>`)
	rows,e:=ibcFamilyRecords(doc,ibcLitters)
	if e!=nil||len(rows)!=2{t.Fatalf("records=%v error=%v",rows,e)}
	if rows[0].Name!="Fixture Sire"||rows[1].Name!="Fixture Dam"||rows[0].DOB!=""||rows[1].Sire!=nil{t.Fatal("litter confused with dog record")}
}
func TestMunichOffers(t *testing.T){
	doc:=regionalFixture(t,`<h1>Aktuelle Offerten von Welpen und Junghunden</h1><a href="/offerte/sample-dog/">zu den Details</a><a href="https://evil.invalid/offerte/other/">zu den Details</a>`)
	paths,e:=munichOfferLinks(doc);if e!=nil||len(paths)!=1{t.Fatalf("paths=%v error=%v",paths,e)}
	detail:=regionalFixture(t,`<h1>Eine aktuelle Welpenofferte</h1><div><h3>Informationen zum Vater</h3></div><div><p>Name: Fixture Sire</p></div><div><h3>Informationen zur Mutter</h3></div><div><p>Name: Fixture Dam</p></div><h3>Züchter</h3><p>Name: Human</p>`)
	rows,e:=munichOfferRecords(detail,paths[0]);if e!=nil||len(rows)!=2{t.Fatalf("records=%v error=%v",rows,e)}
	if rows[0].Name!="Fixture Sire"||rows[1].Name!="Fixture Dam"||rows[0].URL!=munichOrigin+paths[0]{t.Fatalf("wrong parents %+v",rows)}
}
func TestRegionalAmbiguity(t *testing.T){
	rows:=[]Record{{Ref:Ref{Name:"Fixture",ID:"one",Sex:"M"}},{Ref:Ref{Name:"Fixture",ID:"two",Sex:"M"}}}
	if _,e:=regionalSelect(ibcSource,Dog{Name:"Fixture"},nil,rows,true);e==nil{t.Fatal("ambiguous name accepted")}
	if r,e:=regionalSelect(ibcSource,Dog{Name:"Fixture"},nil,rows,false);e!=nil||len(r)!=0{t.Fatal("partial listing accepted unanchored name")}
}

func TestNorthernRecords(t *testing.T){
	doc:=regionalFixture(t,`<div id="d-meta">1 dogs</div><div id="d-pager"><button disabled>Prev</button>Page 1 of 1<button disabled>Next</button></div>
	<table><thead><tr><th>Name</th><th>Sex</th><th>Ch no</th><th>Colour</th><th>DOB</th><th>CC</th><th>RCC</th><th>Sire</th><th>Dam</th><th>Breeder</th><th>Owner</th><th>Heart</th></tr></thead>
	<tbody id="d-body"><tr><td><a data-dog="100">Ch Fixture Dog</a></td><td>Dog</td><td>0999</td><td>B &amp; W</td><td>4 Sept 2020</td><td></td><td></td><td><a data-dog="101">Fixture Sire</a></td><td><a data-dog="102">Fixture Dam</a></td><td>Person</td><td>Person</td><td>0</td></tr></tbody></table>`)
	rows,e:=northernRecords(doc,false);if e!=nil||len(rows)!=1{t.Fatalf("rows=%+v error=%v",rows,e)}
	r:=rows[0]
	if r.Name!="Fixture Dog"||r.ID!="dog:100"||r.Registration!=""||r.DOB!="2020-09-04"||r.Sire.ID!="dog:101"||r.Dam.ID!="dog:102"{t.Fatalf("invalid record %+v",r)}
	pager:=elementID(doc,"d-pager");next:=first(pager,func(n *html.Node)bool{return n.Data=="button"&&nodeText(n)=="Next"});next.Attr=nil
	if _,e=northernRecords(doc,false);e==nil{t.Fatal("incomplete page accepted")}
}
func TestCouncilRecordsAndSharedUKIdentity(t *testing.T){
	doc:=regionalFixture(t,`<div id="meta">1 of 8,000 dogs</div><table><thead><tr><th>Registered name</th><th>Score</th><th>Sex</th><th>HT date added</th></tr></thead>
	<tbody id="body"><tr id="L-F"><td colspan="4">F</td></tr><tr><td><a href="https://www.thenorthernboxerclub.co.uk/cc-records/index.html?dog=100&amp;heart=1">Fixture Dog</a></td><td>0</td><td>D</td><td>01.01.2026</td></tr></tbody></table>`)
	rows,e:=councilRecords(doc);if e!=nil||len(rows)!=1{t.Fatalf("rows=%+v error=%v",rows,e)}
	r:=rows[0];if r.Sex!="M"||r.ID!="dog:100"||r.DOB!=""||r.Registration!=""{t.Fatalf("wrong record %+v",r)}
	a:=Sourced{Source:northernSource,Record:Record{Ref:Ref{Name:"Fixture Dog",ID:"dog:100",Sex:"M",DOB:"2020-01-01"}}}
	b:=Sourced{Source:councilSource,Record:r}
	selected,ambiguous:=exactCandidates(Dog{Name:"Fixture Dog"},[]Sourced{a,b},nil)
	if ambiguous||len(selected)!=2{t.Fatalf("shared published profile was not deduplicated: %v %v",selected,ambiguous)}
	b.Record.ID="ped:100"
	_,ambiguous=exactCandidates(Dog{Name:"Fixture Dog"},[]Sourced{a,b},nil)
	if !ambiguous{t.Fatal("distinct namespace treated as same dog")}
}
func TestRegionalRegistryConfiguration(t *testing.T){
	names:=[]struct{id,env string;gate int}{{ibcSource,"IBC_AUTHORISED",9},{munichSource,"BOXER_KLUB_MUENCHEN_AUTHORISED",10},{northernSource,"NORTHERN_BOXER_CLUB_AUTHORISED",11},{councilSource,"UK_BOXER_BREED_COUNCIL_AUTHORISED",12}}
	for _,x:=range names{
		t.Setenv(x.env,"false")
		if _,_,e:=configureRegistries(nil,sourcePacing{},x.id);e==nil{t.Fatalf("%s enabled without permission",x.id)}
		t.Setenv(x.env,"true")
		r,_,e:=configureRegistries(nil,sourcePacing{},x.id);if e!=nil||len(r)!=1||r[0].Gate.ID!=x.gate||r[0].Info.ID!=x.id{t.Fatalf("configuration %s: %v %v",x.id,r,e)}
	}
}

func TestNorthernOffspringPagination(t *testing.T) {
	doc := regionalFixture(t,`<div id="r-meta">2 results</div><div id="r-pager"><button disabled>Prev</button>Page 1 of 2<button>Next</button></div>
<table><thead><tr><th>Dog</th><th>Sex</th><th>Sire</th><th>Dam</th></tr></thead><tbody id="r-body"><tr><td><a data-dog="201">Child One</a></td><td>Dog</td><td><a data-dog="100">Parent</a></td><td><a data-dog="102">Dam</a></td></tr></tbody></table>`)
	rows,info,err:=northernPageRecords(doc,true)
	if err!=nil||len(rows)!=1||info.Count!=2||info.Page!=1||info.Pages!=2||info.Rows!=1||rows[0].Sire.ID!="dog:100"{t.Fatalf("page %+v rows %+v err %v",info,rows,err)}
	if _,err=northernRecords(doc,true);err==nil{t.Fatal("partial page treated as complete")}
	pager:=elementID(doc,"r-pager")
	next:=first(pager,func(n *html.Node)bool{return n.Data=="button"&&nodeText(n)=="Next"})
	next.Attr=append(next.Attr,html.Attribute{Key:"disabled",Val:""})
	if _,_,err=northernPageRecords(doc,true);err==nil{t.Fatal("disabled Next accepted on non-final page")}
}
