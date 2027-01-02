package main

// Experimental, permission-gated adapter for Breed Archive's public Boxer
// pages. Do not query private endpoints, accounts, or bypass access controls.
import (
 "context"
 "database/sql"
 "errors"
 "fmt"
 "net/url"
 "os"
 "regexp"
 "sort"
 "strconv"
 "strings"
 "time"

 "golang.org/x/net/html"
)

const baSource = "breed-archive"
const baOrigin = "https://boxer.breedarchive.com"
const baHome = "/home/index"
const baDetails = "/animal/view/"
const baTerms = baOrigin+"/home/termsofuse"
var baUUID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
var baSlug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,180}$`)
var baOffspringCount = regexp.MustCompile(`(?i)\boffspring:\s*([0-9]+)\b`)
var baResultCount = regexp.MustCompile(`(?i)^(?:search results[: ]+)?([0-9]+)\s+(?:dogs?|animals?|results?|matches)(?:\s+found)?$`)
var baBirth = regexp.MustCompile(`(?i)^\*\s*(\d{1,2}\s+[a-z]+\s+\d{4})(?:\s*,.*)?$`)

// Keep the UUID first for exact identity matching across renamed slugs,
// while retaining the actual published route to the profile for navigation.
func baPathID(raw string,relative bool)string{
 u,e:=url.Parse(strings.TrimSpace(raw))
 if e!=nil||u.User!=nil||u.Opaque!=""||u.RawQuery!=""||u.ForceQuery||u.Fragment!=""||u.RawPath!=""{return ""}
 if u.Scheme==""&&u.Host==""{if !relative{return ""}}else if u.Scheme!="https"||u.Host!="boxer.breedarchive.com"{return ""}
 if !strings.HasPrefix(u.Path,baDetails){return ""}
 route:=strings.TrimPrefix(u.Path,baDetails)
 if len(route)<38{return ""}
 uuid,slug:=strings.ToLower(route[len(route)-36:]),route[:len(route)-37]
 if route[len(route)-37]!='-'||!baUUID.MatchString(uuid)||!baSlug.MatchString(slug){return ""}
 return uuid+"/"+slug
}
func baStableID(id string)string{
 parts:=strings.Split(id,"/")
 if len(parts)!=2||!baUUID.MatchString(parts[0])||!baSlug.MatchString(parts[1]){return ""}
 return parts[0]
}
func baPath(id string)string{
 uuid:=baStableID(id);if uuid==""{return ""}
 return baDetails+strings.SplitN(id,"/",2)[1]+"-"+uuid
}
func baProfileURL(id string)string{if path:=baPath(id);path!=""{return baOrigin+path};return ""}
func baAnchor(id string,known map[string]bool)bool{
 stable:=baStableID(id);if stable==""{return false}
 for k:=range known{if baStableID(k)==stable{return true}}
 return false
}
func baSeed(ctx context.Context,q querier,dog int64)(string,error){
 var id string
 e:=q.QueryRowContext(ctx,"SELECT source_id FROM registry_seeds WHERE dog_id=$1 AND source=$2",dog,baSource).Scan(&id)
 if errors.Is(e,sql.ErrNoRows){return "",nil};return id,e
}
func baDate(value string)string{
 value=strings.TrimSpace(value)
 for _,layout:=range []string{"2 January 2006","2 Jan 2006","2006-01-02","02.01.2006"}{
  if d,e:=time.Parse(layout,value);e==nil{return d.Format("2006-01-02")}
 }
 return ""
}
func baLabel(value string)string{
 switch strings.ToLower(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value),":"))){
 case "sire","father":return "sire"
 case "dam","mother":return "dam"
 case "registration number","registration no.":return "registration"
 case "sex":return "sex"
 case "date of birth","birth date","born":return "dob"
 case "colour","color","colour & colour marking","color & color marking","coat colour":return "colour"
 }
 return ""
}
func baHeading(n *html.Node)bool{return n.Type==html.ElementNode&&(n.Data=="h1"||n.Data=="h2"||n.Data=="h3")}
func baSectionEnd(n *html.Node)bool{
 if !baHeading(n){return false}
 switch strings.ToLower(nodeText(n)){case "health information","siblings","matings and offspring","pedigree":return true}
 return false
}
func baNext(n *html.Node)*html.Node{
 for x:=n.NextSibling;x!=nil;x=x.NextSibling{if x.Type==html.ElementNode{return x}}
 return nil
}
func baFields(doc *html.Node)(map[string]*html.Node,error){
 out:=map[string]*html.Node{}
 // Handle labelled table rows, definition lists and adjacent label/value
 // elements. Stop before health, siblings, mating cards and pedigree grids.
 for _,n:=range nodes(doc,func(n *html.Node)bool{return n.Type==html.ElementNode}){
  if baSectionEnd(n){break}
  key:=baLabel(nodeText(n));if key==""{continue}
  // Only accept the innermost matching label (not its wrapping containers).
  if first(n,func(x *html.Node)bool{return x!=n&&x.Type==html.ElementNode&&baLabel(nodeText(x))==key})!=nil{continue}
  value:=baNext(n)
  if value==nil&&n.Parent!=nil&&baLabel(nodeText(n.Parent))==key{value=baNext(n.Parent)}
  if value==nil||baLabel(nodeText(value))!=""||baHeading(value){continue}
  if old:=out[key];old!=nil&&normalize(nodeText(old))!=normalize(nodeText(value)){return nil,fmt.Errorf("Breed Archive conflicting %s fields",key)}
  out[key]=value
 }
 return out,nil
}
func baParent(n *html.Node,sex string)(*Ref,error){
 value:=strings.TrimSpace(nodeText(n))
 switch strings.ToLower(value){case "","-","—","unknown","not recorded","no entries":return nil,nil}
 p:=Ref{Sex:sex}
 for _,a:=range nodes(n,func(n *html.Node)bool{return n.Data=="a"}){
  id:=baPathID(attr(a,"href"),true);if id==""{continue}
  if p.ID!=""&&baStableID(p.ID)!=baStableID(id){return nil,errors.New("Breed Archive ambiguous parent links")}
  p.ID,p.Name=id,nodeText(a)
 }
 // Do not invent a parent source ID from a name or slug.
 if p.Name==""{p.Name=value}
 if validRef(p)!=nil{return nil,errors.New("Breed Archive invalid parent name")}
 return &p,nil
}
func baRegistration(r *Ref,value string){
 // The archive frequently publishes unqualified numbers. Do not infer a
 // national registry from country of birth or country of standing.
 registration(r,value)
 if r.Registry!=""{return}
 parts:=strings.Fields(value)
 if len(parts)<2{return}
 switch strings.ToUpper(parts[0]){
 case "AKC","NHSB","LOF","LOSH","LOE","DZB","VDH/DZB","KC","KCSB","ROI","LOI","CKC","ANKC":
  number:=strings.Join(parts[1:]," ")
  if len(number)<=100&&strings.ContainsAny(number,"0123456789"){r.Registry,r.Registration=strings.ToUpper(parts[0]),number}
 }
}
func baProfile(doc *html.Node,id string)(Record,error){
 r:=Record{Ref:Ref{ID:id},URL:baProfileURL(id)}
 if r.URL==""{return r,errors.New("invalid Breed Archive profile identity")}
 heads:=nodes(doc,func(n *html.Node)bool{return n.Data=="h1"})
 if len(heads)!=1{return r,errors.New("Breed Archive profile name not recognised")}
 r.Name=nodeText(heads[0])
 f,e:=baFields(doc);if e!=nil{return r,e}
 r.Sex=registrySex(strings.TrimSpace(nodeText(f["sex"])))
 r.DOB=baDate(nodeText(f["dob"]))
 if r.DOB==""{
  // Public profile heading shows '* day month year, country'. A year-only
  // date stays unknown; never fabricate the first of January.
  for _,n:=range nodes(doc,func(n *html.Node)bool{return n.Type==html.ElementNode}){
   if baSectionEnd(n){break}
   if m:=baBirth.FindStringSubmatch(nodeText(n));len(m)==2{r.DOB=baDate(m[1]);break}
  }
 }
 r.Colour=nodeText(f["colour"])
 baRegistration(&r.Ref,nodeText(f["registration"]))
 // A labelled sex field is required to distinguish the actual profile
 // from a search result, login page or a pedigree diagram.
 if r.Sex==""||normalize(r.Name)==""{return r,errors.New("Breed Archive labelled profile identity not recognised")}
 r.Sire,e=baParent(f["sire"],"M");if e!=nil{return r,e}
 r.Dam,e=baParent(f["dam"],"F");if e!=nil{return r,e}
 for _,p:=range []*Ref{r.Sire,r.Dam}{if p!=nil&&baStableID(p.ID)==baStableID(id){return r,errors.New("Breed Archive self-parent")}}
 if r.Sire!=nil&&r.Dam!=nil&&refKey(r.Sire)==refKey(r.Dam){return r,errors.New("Breed Archive identical parents")}
 if e=validateRecord(r);e!=nil{return r,e}
 return r,nil
}
type baLink struct{ ID,Name string }
func baLinkFrom(a *html.Node)baLink{
 r:=baLink{ID:baPathID(attr(a,"href"),true),Name:nodeText(a)}
 for _,tagName:=range []string{"h2","h3","h4"}{if h:=tag(a,tagName);h!=nil{r.Name=nodeText(h);break}}
 return r
}
func baSearchRows(doc *html.Node)([]baLink,error){
 total:=-1
 for _,n:=range nodes(doc,func(n *html.Node)bool{return n.Type==html.ElementNode}){
  value:=nodeText(n);if len(value)>100{continue}
  if m:=baResultCount.FindStringSubmatch(value);len(m)==2{
   count,e:=strconv.Atoi(m[1]);if e!=nil||count>100{return nil,errors.New("Breed Archive search too broad; refine the query")}
   if total>=0&&count!=total{return nil,errors.New("Breed Archive conflicting search counts")};total=count
  }
  switch strings.ToLower(value){case "no results","no results found","no dogs found","no animals found","no matching animals":if total>0{return nil,errors.New("Breed Archive conflicting search counts")};total=0}
 }
 if total<0{return nil,errors.New("Breed Archive result count not recognised")}
 result:=[]baLink{};seen:=map[string]bool{}
 for _,a:=range nodes(doc,func(n *html.Node)bool{return n.Data=="a"}){
  r:=baLinkFrom(a);key:=baStableID(r.ID);if key==""||normalize(r.Name)==""||seen[key]{continue}
  seen[key]=true;result=append(result,r)
 }
 // Unknown or paginated search results must not be mistaken for a unique
 // dog; no archive-wide harvesting or unbounded enumeration.
 if total!=len(result){return nil,errors.New("Breed Archive incomplete or paginated search results")}
 return result,nil
}
func baOffspringLinks(doc *html.Node)([]baLink,int,error){
 var header *html.Node
 for _,n:=range nodes(doc,baHeading){if strings.EqualFold(nodeText(n),"Matings and offspring"){if header==nil||n.Data=="h2"||header.Data!="h2"{header=n}}}
 inSection:=false
 noEntries:=false
 total:=-1
 links:=[]baLink{};seen:=map[string]bool{}
 for _,n:=range nodes(doc,func(n *html.Node)bool{return n.Type==html.ElementNode}){
  if n==header{inSection=true;continue}
  if !inSection{continue}
  if baHeading(n)&&(strings.EqualFold(nodeText(n),"Pedigree")||n.Data=="h1"||n.Data=="h2"&&header.Data=="h2"){break}
  value:=nodeText(n)
  if len(value)<150{
   if strings.EqualFold(value,"No entries")||strings.EqualFold(value,"No offspring"){noEntries=true}
   if m:=baOffspringCount.FindStringSubmatch(value);len(m)==2{
    count,e:=strconv.Atoi(m[1]);if e!=nil||count>1000{return nil,0,errors.New("Breed Archive offspring count too large")}
    if total>=0&&total!=count{return nil,0,errors.New("Breed Archive conflicting offspring counts")};total=count
   }
  }
  if n.Data=="a"{
   r:=baLinkFrom(n);key:=baStableID(r.ID);if key!=""&&!seen[key]&&normalize(r.Name)!=""{seen[key]=true;links=append(links,r)}
  }
 }
 if inSection&&total<0&&noEntries&&len(links)==0{return nil,0,nil}
 if !inSection||total<0{return nil,0,errors.New("Breed Archive public matings and offspring section not recognised")}
 if total==0{return nil,0,nil}
 if len(links)==0{return nil,total,errors.New("Breed Archive offspring links unavailable")}
 return links,total,nil
}
func baIsChild(r,parent Record)bool{
 if baStableID(r.ID)==baStableID(parent.ID)||r.DOB!=""&&parent.DOB!=""&&r.DOB<=parent.DOB{return false}
 // A mate or a recommendation in the litter section is not an offspring.
 // Require the child's independently published parent link to the root.
 if parent.Sex=="M"&&r.Sire!=nil&&baStableID(r.Sire.ID)==baStableID(parent.ID){return true}
 return parent.Sex=="F"&&r.Dam!=nil&&baStableID(r.Dam.ID)==baStableID(parent.ID)
}
func baQueries(d Dog)[]dutchQuery{
 var out []dutchQuery
 for _,r:=range d.Registrations{if registrationKey(r)!=""{out=append(out,dutchQuery{r.Registration,true});if len(out)==2{break}}}
 if name:=strings.TrimSpace(d.Name);len(name)>=2&&len(name)<=300{out=append(out,dutchQuery{name,false})}
 return out
}

func (s *PublicRegistry) baLookup(ctx context.Context,d Dog,ids map[string]map[string]bool,children map[string][]Sourced)([]Sourced,error){
 if os.Getenv("BREED_ARCHIVE_AUTHORISED")!="true"{return nil,errors.New("Breed Archive automated access requires written permission")}
 if e:=s.ensureRobots(ctx);e!=nil{return nil,e}
 b,e:=newDutchBrowser(ctx,s);if e!=nil{return nil,e};defer b.close()
 known:=map[string]baLink{}
 for id:=range ids[baSource]{if stable:=baStableID(id);stable!=""{if old,ok:=known[stable];!ok||id<old.ID{known[stable]=baLink{ID:id}}}}
 seed:=""
 if s.Gate.DB!=nil{seed,e=baSeed(ctx,s.Gate.DB,d.ID);if e!=nil{return nil,e};if stable:=baStableID(seed);stable!=""{known[stable]=baLink{ID:seed}}}
 load:=func(link baLink)(Record,*html.Node,error){
  var r Record;var doc *html.Node
  err:=s.browserActionNamed(ctx,"open-profile",func(c context.Context)error{var err error;r,doc,err=b.baPage(c,link.ID);return err})
  return r,doc,err
 }
 var found []Record
 var profile *html.Node
 accept:=func(r Record,doc *html.Node,seeded bool)error{
  anchored:=baAnchor(r.ID,ids[baSource])
  if seeded&&!anchored{
   if !poCompatible(d,r.Ref)||!sameName(d,r.Ref)&&!identityMatch(d,r.Ref){return errors.New("Breed Archive supplied profile does not match the selected dog")}
   if ids!=nil{if ids[baSource]==nil{ids[baSource]=map[string]bool{}};ids[baSource][r.ID]=true}
   anchored=true
  }
  if !anchored&&!poCompatible(d,r.Ref){return nil}
  if !anchored&&!identityMatch(d,r.Ref)&&!sameName(d,r.Ref){return nil}
  if len(found)>0&&baStableID(found[0].ID)!=baStableID(r.ID){return errors.New("Breed Archive ambiguous dog; choose a verified profile URL")}
  found=[]Record{r};profile=doc
  return nil
 }
 if len(known)>0{
  if len(known)>1{return nil,errors.New("Breed Archive multiple known profile identities; review before indexing")}
  for _,link:=range known{r,doc,e:=load(link);if e!=nil{return nil,e};if e=accept(r,doc,seed!=""&&baStableID(seed)==baStableID(r.ID));e!=nil{return nil,e}}
 }else{
  for _,q:=range baQueries(d){
   if e=s.browserActionNamed(ctx,"open-home",func(c context.Context)error{return b.navigateRegistryPage(c,baHome)});e!=nil{return nil,e}
   if e=s.browserActionNamed(ctx,"open-search",b.baOpenSearch);e!=nil{return nil,e}
   var rows []baLink;available:=false
   if e=s.browserActionNamed(ctx,searchAction(q.registration),func(c context.Context)error{var err error;rows,available,err=b.baSubmit(c,q);return err});e!=nil{return nil,e}
   if !available{continue}
   var candidates []baLink
   for _,row:=range rows{if normalize(row.Name)==normalize(d.Name)||q.registration&&len(rows)<=2{candidates=append(candidates,row)}}
   if len(candidates)>2{return nil,errors.New("Breed Archive ambiguous search; provide profile URL")}
   for _,link:=range candidates{
    r,doc,e:=load(link);if e!=nil{return nil,e}
    if normalize(link.Name)!=normalize(r.Name){return nil,errors.New("Breed Archive result and profile disagree")}
    if e=accept(r,doc,false);e!=nil{return nil,e}
   }
   if len(found)>0{break}
  }
 }
 if len(found)==0{return nil,nil}
 parent:=found[0]
 out:=[]Sourced{{Source:baSource,Record:parent}}
 if !poCompatible(d,parent.Ref){return out,errors.New("Breed Archive known profile conflicts with indexed identity")}
 if children==nil{return out,nil}
 // The indexed public profile normally already contains the mating section.
 // If not rendered, try only its explicitly labelled visible control.
 links,total,e:=baOffspringLinks(profile)
 if e!=nil{
  var current string
  if err:=b.evaluate(ctx,"location.pathname",&current);err!=nil{return out,err}
  if baStableID(baPathID(current,true))!=baStableID(parent.ID){_,profile,e=load(baLink{ID:parent.ID});if e!=nil{return out,e};links,total,e=baOffspringLinks(profile)}
  if e!=nil{if e=s.browserActionNamed(ctx,"open-offspring",func(c context.Context)error{var err error;links,total,err=b.baOpenOffspring(c,parent.ID);return err});e!=nil{return out,e}}
 }
 if total==0{children[parent.ID]=[]Sourced{};return out,nil}
 // Keep already verified children out of the expensive profile-fetch budget.
 existing:=map[string]bool{}
 if s.Gate.DB!=nil{
  rows,e:=s.Gate.DB.QueryContext(ctx,`SELECT o.source_id FROM observations o JOIN dogs d ON d.id=o.dog_id WHERE o.source=$1 AND (d.sire_id=$2 OR d.dam_id=$2)`,baSource,d.ID)
  if e!=nil{return out,e}
  for rows.Next(){var id string;if e=rows.Scan(&id);e!=nil{rows.Close();return out,e};existing[baStableID(id)]=true};e=rows.Err();rows.Close();if e!=nil{return out,e}
 }
 // Sort deterministically and limit additional page requests in a job.
 sort.SliceStable(links,func(i,j int)bool{return links[i].ID<links[j].ID})
 verified,attempts:=0,0
 for _,link:=range links{
  stable:=baStableID(link.ID)
  if stable==baStableID(parent.ID){continue}
  if existing[stable]{verified++;continue}
  if attempts>=10{continue}
  attempts++
  child,_,err:=load(link)
  if err!=nil{return out,err}
  if !baIsChild(child,parent){continue}
  children[parent.ID]=append(children[parent.ID],Sourced{Source:baSource,Record:child,LookupURL:parent.URL})
  verified++
 }
 if verified!=total{return out,fmt.Errorf("Breed Archive offspring incomplete: verified %d of %d listed dogs; remaining links require review",verified,total)}
 return out,nil
}
