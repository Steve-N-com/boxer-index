package main

import (
 "strings"
 "testing"
 "time"
)

func TestArchiveLinkSelection(t *testing.T){
 base,e:=archiveURL(cediaSource,"https://cedia.fr/default.asp?Annee=2025&ChoixMenu=Resultats&FiltreDepart=Race&ID_club=&ID_race=21111&ListeTypeExpo=TypeTous")
 if e!=nil{t.Fatal(e)}
 doc:=expoDoc(t,`<a href="/default.asp?ChoixMenu=DetailRes&amp;CodeExpoRes=123&amp;ID_raceRes=21111">show</a>
 <a href="/default.asp?ID_raceRes=21111&amp;CodeExpoRes=123&amp;ChoixMenu=DetailRes">duplicate</a>
 <a href="/default.asp?ChoixMenu=DetailRes&amp;CodeExpoRes=124&amp;ID_raceRes=21121">other colour</a>
 <a href="https://other.example/default.asp?ChoixMenu=DetailRes&amp;CodeExpoRes=123&amp;ID_raceRes=21111">external</a>
 <a href="/default.asp?ChoixMenu=DetailRes&amp;CodeExpoRes=123">all breeds</a>`)
 links,e:=archiveLinks(cediaSource,base,doc)
 if e!=nil||len(links)!=1||!strings.Contains(links[0],"CodeExpoRes=123"){t.Fatalf("%v %v",links,e)}
 base,e=archiveURL(afExhibitionSource,"https://www.afboxer.com/Expositions/resultats-expos-2024.html");if e!=nil{t.Fatal(e)}
 links,e=archiveLinks(afExhibitionSource,base,expoDoc(t,`<a href="../Catalogue/resultats.php?supok=187">catalogue</a><a href="old.pdf">PDF</a><a href="https://other.example/Catalogue/resultats.php?supok=1">outside</a>`))
 if e!=nil||len(links)!=1||!strings.HasSuffix(links[0],"supok=187"){t.Fatalf("%v %v",links,e)}
 for _,bad:=range []string{"https://www.afboxer.com/Expositions/expos.php","https://www.afboxer.com/Expositions/resultats-expos-2024.html?redirect=x","https://www.afboxer.com.evil.example/Expositions/resultats-expos-2024.html"}{
  if _,e:=archiveURL(afExhibitionSource,bad);e==nil{t.Fatalf("accepted %s",bad)}
 }
}
func TestArchiveOnlyConfiguration(t *testing.T){
 t.Setenv("CEDIA_AUTHORISED","true");t.Setenv("AFBOXER_AUTHORISED","true")
 t.Setenv("CEDIA_CATALOGUES","");t.Setenv("AFBOXER_EXHIBITION_CATALOGUES","")
 t.Setenv("CEDIA_ARCHIVES","https://cedia.fr/default.asp?ChoixMenu=Resultats&FiltreDepart=Race&ID_race=21111&Annee=2025")
 t.Setenv("AFBOXER_EXHIBITION_ARCHIVES","https://www.afboxer.com/Expositions/resultats-expos-2024.html")
 t.Setenv("AFBOXER_LITTER_CATALOGUES","https://www.afboxer.com/Chiots/affiche_portee_NE.php")
 pacing:=sourcePacing{10*time.Second,20*time.Second}
 sources,_,e:=configureRegistries(nil,pacing,"cedia,afboxer-exhibitions,afboxer")
 if e!=nil||len(sources)!=3{t.Fatalf("%v %v",sources,e)}
 if len(sources[0].archiveURLs)!=1||len(sources[1].archiveURLs)!=1||len(sources[2].afExtraURLs)!=1||sources[1].Gate.ID!=sources[2].Gate.ID||sources[0].Gate.Pacing!=pacing{t.Fatal("archive configuration/gate mismatch")}
}
func TestAFEmptyRegionalListing(t *testing.T){
 r,e:=afLitterRecords(expoDoc(t,`<p>Il n'y a actuellement aucune annonce dans cette région.</p>`),afOrigin)
 if e!=nil||len(r)!=0{t.Fatalf("%v %v",r,e)}
}
