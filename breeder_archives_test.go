package main

import (
 "net/netip"
 "testing"
 "time"
)

func TestBreederArchiveConfiguration(t *testing.T){
 t.Setenv("BREEDER_ARCHIVES_AUTHORISED","false")
 if _,_,e:=configureRegistries(nil,sourcePacing{},breederSource);e==nil{t.Fatal("enabled without permission")}
 t.Setenv("BREEDER_ARCHIVES_AUTHORISED","true")
 t.Setenv("BREEDER_ARCHIVES",`[{"url":"https://www.contilia.com/breeding/breeding.htm","format":"contilia","affix":"con Tilia"},{"url":"https://breeder.example/pedigree","format":"table"}]`)
 p:=sourcePacing{10*time.Second,20*time.Second}
 sources,_,e:=configureRegistries(nil,p,breederSource)
 if e!=nil||len(sources)!=1||len(sources[0].breederArchives)!=2{t.Fatalf("%v %v",sources,e)}
 for _,a:=range sources[0].breederArchives{if a.registry.Gate.ID!=16||a.registry.Gate.Pacing!=p{t.Fatal("incorrect pacing")}}
 for _,bad:=range []string{"http://breeder.example/a","https://127.0.0.1/a","https://[::1]/a","https://breeder.example:444/a","https://user@breeder.example/a","https://kennel.chiens-de-france.com/a","https://www.centrale-canine.fr/a","https://local.internal/a"}{
  if _,e:=breederURL(bad);e==nil{t.Fatalf("accepted %s",bad)}
 }
 for _,bad:=range []string{"127.0.0.1","10.0.0.1","169.254.169.254","172.16.0.1","100.64.0.1","::1","fc00::1","::ffff:192.168.1.1","64:ff9b::a00:1","192.0.2.1"} {
  if publicBreederIP(netip.MustParseAddr(bad)){t.Fatalf("accepted %s",bad)}
 }
 if !publicBreederIP(netip.MustParseAddr("8.8.8.8")){t.Fatal("public IP denied")}
}

func TestConTiliaNamedLitters(t *testing.T){
 const location="https://www.contilia.com/breeding/breeding.htm"
 doc:=expoDoc(t,`<p>S1 litter - 22/04/2021 (1/1) natural birth<br>Over The Moon con Tilia &amp; <a href="dog.html">Other Dam</a><br><a href="pedigree.html">Pedigree</a><br>Starlight, Shining Star</p>
 <p>* * *</p><p>O litter - 25/04/2018 (1/1)<br>Earlier Sire &amp; Earlier Dam<br>Pedigree</p><table><tr><td>Other Pup</td><td>Over The Moon</td></tr></table>
 <p>* * *</p><p>U litter - 25/04/2019 (2/2)<br>Unknown Sire &amp; Unknown Dam<br>Pedigree<br>Unnamed</p>`)
 records,e:=conTiliaRecords(doc,location,"con Tilia")
 if e!=nil||len(records)!=4{t.Fatalf("%+v %v",records,e)}
 d:=Dog{Name:"Over The Moon con Tilia",DOB:"2018-04-25",Sex:"M"}
 children:=map[string][]Sourced{}
 selected,e:=exhibitionSelect(breederSource,d,nil,records,children,true)
 if e!=nil||len(selected)!=1||len(children[""])!=2{t.Fatalf("%+v %+v %v",selected,children,e)}
 for _,child:=range children[""]{
  if child.Record.URL!=location||child.Record.Sex!=""||!matches(d,*child.Record.Sire,breederSource,nil){t.Fatalf("bad child %+v",child)}
 }
}
func TestBreederTableExplicitParents(t *testing.T){
 const location="https://breeder.example/litters"
 doc:=expoDoc(t,`<table><tr><th>Name</th><th>DOB</th><th>Sire</th><th>Dam</th><th>Sire registration</th><th>Registration</th></tr>
 <tr><td>Example Dog</td><td>2025-01-02</td><td>Example Father</td><td>Example Mother</td><td>LOF 123456</td><td>LOF 654321</td></tr>
 <tr><td>Unnamed puppies</td><td></td><td>Example Father</td><td>Example Mother</td><td></td><td></td></tr></table>`)
 r,e:=breederTableRecords(doc,location)
 if e!=nil||len(r)!=1||r[0].Sire.Registration!="123456"||r[0].URL!=location{t.Fatalf("%+v %v",r,e)}
}
