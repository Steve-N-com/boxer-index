package main

// Administrator-selected public Boxer breeder archives. Never discover domains
// or follow a breeder's external links. Each page uses the normal robots and
// PostgreSQL request gate; the shared gate is deliberately conservative.
import (
 "context"
 "crypto/sha256"
 "encoding/json"
 "errors"
 "fmt"
 "net"
 "net/http"
 "net/netip"
 "net/url"
 "regexp"
 "strconv"
 "strings"
 "time"

 "golang.org/x/net/html"
)

const breederSource = "breeder-archives"

type breederArchive struct {
 URL string `json:"url"`
 Format string `json:"format"`
 Affix string `json:"affix,omitempty"`
 registry *PublicRegistry
}

func breederURL(raw string)(*url.URL,error){
 u,e:=url.Parse(strings.TrimSpace(raw))
 if e!=nil || u.Scheme!="https" || u.User!=nil || u.Fragment!="" || u.Opaque!="" || u.Port()!="" || u.Hostname()!=u.Host || len(u.String())>1000 {return nil,errors.New("breeder archive requires a public HTTPS URL")}
 host:=strings.ToLower(u.Hostname())
 if !strings.Contains(host,".") || strings.HasSuffix(host,".") || net.ParseIP(host)!=nil || strings.ContainsAny(host,"\\%") || strings.HasSuffix(host,".local") || strings.HasSuffix(host,".localhost") || strings.HasSuffix(host,".internal") {return nil,errors.New("invalid breeder archive host")}
 // Never use independent websites as a route to providers that deny access.
 for _,blocked:=range []string{"chiens-de-france.com","chiensdefrance.com","chiens-de-france.fr","centrale-canine.fr","centrale-canine.com","cedia.fr","afboxer.com"}{
  if host==blocked||strings.HasSuffix(host,"."+blocked){return nil,errors.New("registry host is not an independent breeder archive")}
 }
 if _,e=url.ParseQuery(u.RawQuery);e!=nil{return nil,e}
 u.Host=host
 if u.Path==""{u.Path="/"}
 return u,nil
}

func breederConfig(value string, gate *sourceGate, info RegistryInfo)([]breederArchive,error){
 var archives []breederArchive
 if e:=json.Unmarshal([]byte(value),&archives);e!=nil||len(archives)==0||len(archives)>8{return nil,errors.New("BREEDER_ARCHIVES must contain 1–8 JSON archive objects")}
 seen:=map[string]bool{}
 origins:=map[string]*PublicRegistry{}
 for i:=range archives{
  a:=&archives[i]
  u,e:=breederURL(a.URL);if e!=nil{return nil,e}
  if a.Format!="table" && a.Format!="contilia"{return nil,errors.New("breeder archive format must be table or contilia")}
  if a.Format=="contilia" && (u.Host!="www.contilia.com" || u.Path!="/breeding/breeding.htm" || u.RawQuery!="" || normalize(a.Affix)!="contilia"){return nil,errors.New("contilia format requires the official breeding page and con Tilia affix")}
  if a.Format=="table" && a.Affix!="" {return nil,errors.New("table format requires full published names, not an affix")}
  a.URL=u.String()
  if seen[a.URL]{return nil,errors.New("duplicate breeder archive URL")};seen[a.URL]=true
  origin:=u.Scheme+"://"+u.Host
  if origins[origin]==nil{
   origins[origin]=&PublicRegistry{Info:info,Origin:origin,Client:breederClient(u.Host),Gate:gate}
  }
  a.registry=origins[origin]
 }
 return archives,nil
}

// Pin each connection to an independently checked public address. This
// prevents DNS rebinding to a private Swarm/database/metadata endpoint.
var nonPublicBreederNetworks = []netip.Prefix{
 netip.MustParsePrefix("0.0.0.0/8"),netip.MustParsePrefix("100.64.0.0/10"),
 netip.MustParsePrefix("192.0.0.0/24"),netip.MustParsePrefix("192.0.2.0/24"),
 netip.MustParsePrefix("198.18.0.0/15"),netip.MustParsePrefix("198.51.100.0/24"),
 netip.MustParsePrefix("203.0.113.0/24"),netip.MustParsePrefix("240.0.0.0/4"),
 netip.MustParsePrefix("64:ff9b::/96"),netip.MustParsePrefix("64:ff9b:1::/48"),
 netip.MustParsePrefix("2001::/23"),netip.MustParsePrefix("2001:db8::/32"),
 netip.MustParsePrefix("2002::/16"),netip.MustParsePrefix("3fff::/20"),
}
func publicBreederIP(ip netip.Addr)bool{
 ip=ip.Unmap()
 if !ip.IsGlobalUnicast()||ip.IsPrivate()||ip.IsLinkLocalUnicast()||ip.IsLoopback(){return false}
 if ip.Is6()&&!netip.MustParsePrefix("2000::/3").Contains(ip){return false}
 for _,prefix:=range nonPublicBreederNetworks{if prefix.Contains(ip){return false}}
 return true
}
func breederClient(host string)*http.Client{
 client:=newConnector("","").Client
 transport:=http.DefaultTransport.(*http.Transport).Clone()
 transport.Proxy=nil
 transport.DialContext=func(ctx context.Context,network,address string)(net.Conn,error){
  h,p,e:=net.SplitHostPort(address)
  if e!=nil||h!=host||p!="443"{return nil,errors.New("unexpected breeder connection target")}
  ips,e:=net.DefaultResolver.LookupNetIP(ctx,"ip",host);if e!=nil{return nil,e}
  if len(ips)==0{return nil,errors.New("breeder host has no public address")}
  for _,ip:=range ips{if !publicBreederIP(ip){return nil,errors.New("breeder host resolves to a non-public address")}}
  dialer:=net.Dialer{Timeout:10*time.Second}
  var last error
  for _,ip:=range ips{
   conn,e:=dialer.DialContext(ctx,network,net.JoinHostPort(ip.String(),p));if e==nil{return conn,nil};last=e
  }
  return nil,last
 }
 client.Transport=transport
 return client
}

func breederID(location string,r Ref)string{
 return fmt.Sprintf("breeder:%x",sha256.Sum256([]byte(location+"\x00"+normalize(r.Name)+"\x00"+r.DOB+"\x00"+registrationKey(r))))
}

// Explicit table columns only: do not infer parentage from nearby prose,
// photo captions, owner details or unnamed litter counts.
func breederTableRecords(doc *html.Node,location string)([]Record,error){
 var records []Record
 for _,table:=range nodes(doc,func(n *html.Node)bool{return n.Data=="table"}){
  var index map[string]int
  for _,row:=range nodes(table,func(n *html.Node)bool{return n.Data=="tr"}){
   // Do not process a nested table twice.
   ancestor:=row.Parent
   for ancestor!=nil&&ancestor.Data!="table"{ancestor=ancestor.Parent}
   if ancestor!=table{continue}
   cells:=afCells(row)
   if len(cells)==0{continue}
   if index==nil{
    h:=map[string]int{}
    for i,c:=range cells{h[afLabel(c)]=i}
    if _,ok:=h["name"];!ok{continue}
    if _,ok:=h["dob"];!ok{continue}
    if _,ok:=h["sire"];!ok{continue}
    if _,ok:=h["dam"];!ok{continue}
    index=h;continue
   }
   get:=func(k string)string{if i,ok:=index[k];ok&&i<len(cells){return cells[i]};return ""}
   r:=Record{Ref:Ref{Name:get("name"),DOB:expoDate(get("dob")),Sex:sccSex(get("sex"))},URL:location}
   expoRegistration(&r.Ref,get("registration"))
   r.Sire=expoParent(get("sire"),"M");r.Dam=expoParent(get("dam"),"F")
   if r.Sire!=nil{r.Sire.DOB=expoDate(get("siredob"));expoRegistration(r.Sire,get("sireregistration"))}
   if r.Dam!=nil{r.Dam.DOB=expoDate(get("damdob"));expoRegistration(r.Dam,get("damregistration"))}
   if r.DOB==""||r.Sire==nil||r.Dam==nil{continue}
   r.ID=breederID(location,r.Ref)
   if validateRecord(r)==nil{records=append(records,r)}
  }
 }
 if len(records)==0||len(records)>10000{return nil,errors.New("breeder named pedigree table not recognised or too large")}
 return records,nil
}

var conLitter=regexp.MustCompile(`(?i)^([a-z])[0-9]* litter\s*-\s*([0-9]{1,2}/[0-9]{1,2}/[0-9]{4})\s*\(([0-9]+)/([0-9]+)\)`)
var conTitle=regexp.MustCompile(`(?i)^(?:(?:mch|jch|ch)\.\s*)+`)
var conName=regexp.MustCompile(`^[\pL][\pL\pN .’'&-]{0,69}$`)

// Collect visible text in order, preserving cell and line boundaries. Inline
// links/formatting do not break a parent's printed name.
func breederLines(doc *html.Node)[]string{
 var lines []string
 var b strings.Builder
 flush:=func(){if t:=strings.Join(strings.Fields(b.String())," ");t!=""{lines=append(lines,t)};b.Reset()}
 var walk func(*html.Node)
 walk=func(n *html.Node){
  if n==nil{return}
  if n.Type==html.TextNode{b.WriteString(n.Data);return}
  if n.Type==html.ElementNode&&(n.Data=="script"||n.Data=="style"||n.Data=="img"){return}
  block:=strings.Contains(" p div td th tr br hr h1 h2 h3 h4 li "," "+n.Data+" ")
  if block{flush()}
  for c:=n.FirstChild;c!=nil;c=c.NextSibling{walk(c)}
  if block{flush()}
 }
 walk(doc);flush();return lines
}

// con Tilia publishes litter dates, parent names and named puppies. Only
// accept simple complete litter blocks (exact published count of named pups).
// More complicated historical captions or ambiguous names are skipped.
func conTiliaRecords(doc *html.Node,location,affix string)([]Record,error){
 var records []Record
 lines:=breederLines(doc)
 for i,line:=range lines{
  m:=conLitter.FindStringSubmatch(line);if len(m)!=5{continue}
  dob:=expoDate(m[2]);male,_:=strconv.Atoi(m[3]);female,_:=strconv.Atoi(m[4]);count:=male+female
  if dob==""||count<1||count>20{continue}
  end:=i+1
  for end<len(lines)&&!strings.Contains(strings.ToLower(lines[end])," litter -")&&strings.TrimSpace(lines[end])!="* * *"{end++}
  block:=lines[i+1:end]
  if len(block)<3{continue}
  parent:=strings.Split(block[0]," & ");if len(parent)!=2||normalize(parent[0])==normalize(parent[1]){continue}
  sire,dam:=expoParent(parent[0],"M"),expoParent(parent[1],"F")
  if sire==nil||dam==nil||!strings.EqualFold(block[1],"pedigree"){continue}
  names:=map[string]string{}
  for _,caption:=range block[2:]{
   for _,name:=range strings.Split(caption,","){
    name=conTitle.ReplaceAllString(strings.TrimSpace(name),"")
    if !conName.MatchString(name)||!strings.HasPrefix(strings.ToLower(name),strings.ToLower(m[1])){continue}
    if !strings.HasSuffix(normalize(name),normalize(affix)){name+=" "+affix}
    names[normalize(name)]=name
   }
  }
  if len(names)!=count{continue}
  for _,name:=range names{
   r:=Record{Ref:Ref{Name:name,DOB:dob},URL:location,Sire:sire,Dam:dam}
   r.ID=breederID(location,r.Ref)
   if validateRecord(r)==nil{records=append(records,r)}
  }
 }
 if len(records)==0||len(records)>10000{return nil,errors.New("no unambiguous named con Tilia litters recognized")}
 // The breeder explicitly uses its own full kennel names in subsequent
 // litters. A unique earlier named puppy in this very archive can supply
 // its source-local ID and DOB; never apply this to another kennel.
 byName:=map[string][]Ref{}
 for _,r:=range records{byName[normalize(r.Name)]=append(byName[normalize(r.Name)],r.Ref)}
 for i:=range records{
  for _,p:=range []**Ref{&records[i].Sire,&records[i].Dam}{
   if *p==nil||!strings.HasSuffix(normalize((*p).Name),normalize(affix)){continue}
   candidates:=byName[normalize((*p).Name)]
   if len(candidates)!=1||candidates[0].DOB>=records[i].DOB{continue}
   matched:=candidates[0];matched.Sex=(*p).Sex;*p=&matched
  }
 }
 return records,nil
}

func (s *PublicRegistry) breederLookup(ctx context.Context,d Dog,ids map[string]map[string]bool,children map[string][]Sourced)([]Sourced,error){
 var all []Record
 var warnings error
 if s.exhibitionCache==nil{s.exhibitionCache=map[string]exhibitionPage{}}
 for _,a:=range s.breederArchives{
  if cached,ok:=s.exhibitionCache[a.URL];ok&&time.Now().Before(cached.until){all=append(all,cached.records...);continue}
  u,e:=breederURL(a.URL);if e!=nil{return nil,e}
  doc,e:=a.registry.get(ctx,u.EscapedPath(),u.Query())
  if e!=nil{warnings=errors.Join(warnings,e);break}
  if doc==nil{warnings=errors.Join(warnings,errors.New("breeder archive missing"));continue}
  var records []Record
  if a.Format=="contilia"{records,e=conTiliaRecords(doc,a.URL,a.Affix)}else{records,e=breederTableRecords(doc,a.URL)}
  if e!=nil{warnings=errors.Join(warnings,e);continue}
  s.exhibitionCache[a.URL]=exhibitionPage{records:records,until:time.Now().Add(24*time.Hour)}
  all=append(all,records...)
 }
 // Use the same reverse-parent candidates, strong identity checks and
 // provenance handling as historical exhibitions.
 selected,e:=exhibitionSelect(breederSource,d,ids,all,children,warnings==nil)
 return selected,errors.Join(warnings,e)
}
