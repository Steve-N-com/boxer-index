package main

import (
 "context"
 "errors"
 "fmt"
 "net/url"
 "regexp"
 "strings"
 "time"

 "golang.org/x/net/html"
)

const archivePageLimit = 256
const archiveFetchLimit = 4
var afArchivePath = regexp.MustCompile(`^/Expositions/resultats-expos-(19|20)[0-9]{2}\.html$`)
var archiveYear = regexp.MustCompile(`^(19|20)[0-9]{2}$`)

type archiveIndex struct {
 links []string
 until time.Time
}

func archiveURL(source, raw string) (*url.URL, error) {
 u,e:=url.Parse(strings.TrimSpace(raw))
 if e!=nil || u.Scheme!="https" || u.User!=nil || u.Fragment!="" || u.Opaque!="" {return nil,errors.New("invalid exhibition archive URL")}
 q,e:=url.ParseQuery(u.RawQuery)
 if e!=nil {return nil,e}
 switch source {
 case cediaSource:
  if u.Host=="cedia.fr" {u.Host="www.cedia.fr"}
  if u.Host!="www.cedia.fr" || u.Path!="/default.asp" || q.Get("ChoixMenu")!="Resultats" || q.Get("FiltreDepart")!="Race" || !cediaBoxerRace(q.Get("ID_race")) {return nil,errors.New("select a Boxer-specific CEDIA archive")}
  for k,v:=range q {
   if len(v)!=1 || !strings.Contains(" Annee ChoixMenu FiltreDepart ID_race ID_club ListeTypeExpo "," "+k+" ") || len(v[0])>100 {return nil,errors.New("invalid CEDIA archive parameter")}
  }
  if y:=q.Get("Annee");y!=""&&!archiveYear.MatchString(y){return nil,errors.New("invalid archive year")}
  if q.Get("ID_club")!="" {return nil,errors.New("unsupported archive club filter")}
 case afExhibitionSource:
  if u.Host!="www.afboxer.com" || !afArchivePath.MatchString(u.Path) || len(q)!=0 {return nil,errors.New("select an AFBoxer annual HTML results page")}
 default:return nil,errors.New("unsupported archive source")
 }
 u.RawQuery=q.Encode()
 return u,nil
}
func cediaBoxerRace(value string) bool {return value=="21111" || value=="21121" || value=="21131"}

func archiveConfig(source,value string)([]string,error){
 var out []string
 seen:=map[string]bool{}
 for _,raw:=range strings.Split(value,","){
  if strings.TrimSpace(raw)==""{continue}
  u,e:=archiveURL(source,raw);if e!=nil{return nil,e}
  if !seen[u.String()]{out=append(out,u.String());seen[u.String()]=true}
 }
 if len(out)>8{return nil,errors.New("select at most eight archive index pages")}
 return out,nil
}

// Follow only actual links to recognized catalogues. Never enumerate event IDs,
// follow unrelated off-site links, or download PDF files.
func archiveLinks(source string,base *url.URL,doc *html.Node)([]string,error){
 var out []string
 seen:=map[string]bool{}
 for _,a:=range nodes(doc,func(n *html.Node)bool{return n.Data=="a"}){
  ref,e:=url.Parse(attr(a,"href"));if e!=nil{continue}
  target,e:=exhibitionURL(source,base.ResolveReference(ref).String());if e!=nil{continue}
  if source==cediaSource && target.Query().Get("ID_raceRes")!=base.Query().Get("ID_race"){continue}
  if !seen[target.String()]{out=append(out,target.String());seen[target.String()]=true}
  if len(out)>archivePageLimit{return nil,errors.New("too many event links; narrow the archive selection")}
 }
 if len(out)==0{return nil,errors.New("no supported HTML exhibition links found")}
 return out,nil
}

func (s *PublicRegistry) archiveCatalogues(ctx context.Context)([]string,error){
 if s.archiveCache==nil{s.archiveCache=map[string]archiveIndex{}}
 var out []string
 seen:=map[string]bool{}
 for _,raw:=range s.archiveURLs{
  u,e:=archiveURL(s.Info.ID,raw);if e!=nil{return out,e}
  cached,ok:=s.archiveCache[raw]
  if !ok||time.Now().After(cached.until){
   doc,e:=s.get(ctx,u.Path,u.Query());if e!=nil{return out,e}
   if doc==nil{return out,errors.New("archive page missing")}
   links,e:=archiveLinks(s.Info.ID,u,doc);if e!=nil{return out,e}
   cached=archiveIndex{links:links,until:time.Now().Add(24*time.Hour)}
   s.archiveCache[raw]=cached
  }
  for _,link:=range cached.links{
   if !seen[link]{out=append(out,link);seen[link]=true}
   if len(out)>archivePageLimit{return out[:archivePageLimit],fmt.Errorf("archive selection exceeds %d events; narrow the configured years",archivePageLimit)}
  }
 }
 return out,nil
}
