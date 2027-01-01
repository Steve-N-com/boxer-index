package main

// Experimental LOF Select adapter. The provider publishes a public search
// page and dog-profile tabs; only the ordinary interface is used.
import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const sccSource = "centrale-canine"
const sccOrigin = "https://www.centrale-canine.fr"
const sccSearchPath = "/lofselect/recherche-chien"
// LOF Select publishes dog profiles below /lofselect/chien/. Accept
// the historical short route for saved links and source identity, but
// use the observed LOF Select route for new links and browser navigation.
const sccDogPath = "/lofselect/chien/"
const sccLegacyDogPath = "/chien/"

var sccSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,180}-[0-9]{1,15}$`)
var sccCount = regexp.MustCompile(`(?i)^([0-9]+)\s+(?:résultats?|chiens? trouvés?|descendants?|chiots?|chiens?)$`)
var sccLitterCount = regexp.MustCompile(`(?i)^\d+\s+portées?\s*(?:[,;–-]|et|/)\s*(\d+)\s+chiots?$`)
var sccPuppyCount = regexp.MustCompile(`(?i)^nombre de (?:chiots|descendants)\s*:\s*(\d+)$`)

func sccProfileID(raw string, relative bool) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return ""
	}
	if u.Scheme == "" && u.Host == "" {
		if !relative { return "" }
	} else if u.Scheme != "https" || u.Host != "www.centrale-canine.fr" {
		return ""
	}
	prefix:=sccDogPath
	if strings.HasPrefix(u.Path,sccLegacyDogPath){prefix=sccLegacyDogPath}
	if !strings.HasPrefix(u.Path,prefix) { return "" }
	id := strings.TrimPrefix(u.Path,prefix)
	if !sccSlug.MatchString(id) { return "" }
	return id
}

func sccSeed(ctx context.Context,q querier,dogID int64)(string,error){
	var id string
	err:=q.QueryRowContext(ctx,"SELECT source_id FROM registry_seeds WHERE dog_id=$1 AND source=$2",dogID,sccSource).Scan(&id)
	if errors.Is(err,sql.ErrNoRows){return "",nil}
	return id,err
}

func sccRegistration(r *Ref,value string) {
	// LOF values are numbers, optionally with their published confirmation
	// suffix. Do not equate arbitrary identification/microchip or litter IDs.
	cdfRegistration(r,value)
}
func sccSex(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "mâle","male","masculin","♂","m":return "M"
	case "femelle","féminin","♀","f":return "F"
	default:return ""
	}
}
func sccDate(value string) string {
	value=strings.TrimSpace(value)
	if v:=registryDate(strings.ReplaceAll(value,"/","-"));v!="" {return v}
	parts:=strings.Fields(strings.ToLower(value))
	if len(parts)!=3 {return ""}
	months:=map[string]time.Month{"janvier":1,"février":2,"fevrier":2,"mars":3,"avril":4,"mai":5,"juin":6,"juillet":7,"août":8,"aout":8,"septembre":9,"octobre":10,"novembre":11,"décembre":12,"decembre":12}
	month:=months[parts[1]]
	dayText:=parts[0];if dayText=="1er"{dayText="1"}
	day,e1:=strconv.Atoi(dayText);year,e2:=strconv.Atoi(parts[2])
	if month==0||e1!=nil||e2!=nil||year<1800||year>9999||day<1||day>31{return ""}
	t:=time.Date(year,month,day,0,0,0,0,time.UTC)
	if t.Day()!=day||t.Month()!=month{return ""}
	return t.Format("2006-01-02")
}

func sccLabel(v string) string {
	return strings.ToLower(strings.TrimSpace(strings.TrimSuffix(v,":")))
}
func sccHeading(n *html.Node) bool {
	return n.Type==html.ElementNode && (n.Data=="h1"||n.Data=="h2"||n.Data=="h3"||n.Data=="h4"||n.Data=="h5"||n.Data=="h6")
}
type sccToken struct {
	Text string
	ID string
	Heading bool
}

func sccTokens(doc *html.Node) []sccToken {
	var out []sccToken
	var walk func(*html.Node)
	walk=func(n *html.Node){
		if n==nil{return}
		if n.Type==html.ElementNode{
			switch n.Data{
			case "script","style","template","noscript","nav","footer":return
			case "a":
				if id:=sccProfileID(attr(n,"href"),true);id!=""{
					out=append(out,sccToken{Text:nodeText(n),ID:id});return
				}
			case "img","i","svg":
				// Explicit sex labels provided by the site's accessible icons.
				for _,key:=range []string{"alt","aria-label","title"}{
					if v:=attr(n,key);sccSex(v)!=""{out=append(out,sccToken{Text:v});return}
				}
			}
			if sccHeading(n){
				out=append(out,sccToken{Text:nodeText(n),ID:sccProfileID(attr(tag(n,"a"),"href"),true),Heading:true});return
			}
		}
		if n.Type==html.TextNode{
			if v:=strings.Join(strings.Fields(n.Data)," ");v!=""{out=append(out,sccToken{Text:v})}
		}
		for child:=n.FirstChild;child!=nil;child=child.NextSibling{walk(child)}
	}
	walk(doc)
	return out
}

func sccRole(text string)(role,name string) {
	text=strings.TrimSpace(text)
	for _,p:=range []struct{label,role string}{{"père","sire"},{"mère","dam"}}{
		lower:=strings.ToLower(text)
		if lower==p.label||lower==p.label+":"{return p.role,""}
		if strings.HasPrefix(lower,p.label+":")||strings.HasPrefix(lower,p.label+" :"){
			return p.role,strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text[len(p.label):]),":"))
		}
	}
	return "",""
}
func sccTabs(text string)bool{
	switch sccLabel(text){case "pedigree","pédigree","adn et santé","exposition","utilisation","collatéraux","descendance":return true}
	return false
}

// Only the identity summary before the pedigree/descendants tabs is used.
// Parent roles are taken from the explicit Père/Mère labels, never from
// arbitrary links in the graphical five-generation chart.
func sccProfile(doc *html.Node,id string)(Record,error){
	if !sccSlug.MatchString(id){return Record{},errors.New("invalid LOF Select profile link")}
	return sccProfileAt(doc,id,sccOrigin+sccDogPath+id)
}

// sccProfileAt parses a profile whose identity and URL were already validated
// by the caller. Manual imports also support numeric LOF Select profile links.
func sccProfileAt(doc *html.Node,id,location string)(Record,error){
	h:=tag(doc,"h1")
	name:=nodeText(h)
	if name==""{return Record{},errors.New("LOF Select dog heading missing")}
	r:=Record{Ref:Ref{ID:id,Name:name},URL:location}
	for _,icon:=range nodes(h,func(n *html.Node)bool{return n.Data=="img"||n.Data=="i"||n.Data=="svg"}){
		for _,key:=range []string{"alt","aria-label","title"}{
			if sex:=sccSex(attr(icon,key));sex!=""{
				if r.Sex!=""&&r.Sex!=sex{return r,errors.New("LOF Select conflicting sex")}
				r.Sex=sex
			}
		}
	}
	tokens:=sccTokens(doc)
	active,boxer,sireSeen,damSeen:=false,false,false,false
	role:=""
	for i,t:=range tokens{
		if !active{
			if t.Heading&&t.Text==name{active=true}
			continue
		}
		if sccTabs(t.Text){break}
		if nextRole,parentName:=sccRole(t.Text);nextRole!=""{
			role=nextRole
			p:=&Ref{Name:parentName,ID:t.ID,Sex:"M"}
			if role=="sire"{if sireSeen{return r,errors.New("LOF Select duplicate sire role")};sireSeen=true;r.Sire=p}else{if damSeen{return r,errors.New("LOF Select duplicate dam role")};damSeen=true;p.Sex="F";r.Dam=p}
			continue
		}
		if role!=""{
			p:=r.Sire;if role=="dam"{p=r.Dam}
			if t.ID!="" && (p.Name==""||normalize(t.Text)==normalize(p.Name)){
				if p.ID!=""&&p.ID!=t.ID{return r,errors.New("LOF Select conflicting parent link")}
				p.ID=t.ID;if p.Name==""{p.Name=t.Text}
			}
			if sccLabel(t.Text)=="numéro lof"||sccLabel(t.Text)=="lof"{
				if i+1<len(tokens){sccRegistration(p,tokens[i+1].Text)}
			}else if strings.HasPrefix(strings.ToLower(t.Text),"numéro lof :"){
				sccRegistration(p,strings.TrimSpace(t.Text[len("Numéro LOF :"):]))
			}else if p.Name==""&&!t.Heading&&t.ID==""&&sccLabel(t.Text)!="identifiant"&&sccLabel(t.Text)!="numéro lof"{
				// Unknown parents remain absent; do not infer a name from a later section.
				if sccLabel(t.Text)=="inconnu"||sccLabel(t.Text)=="non renseigné"||t.Text=="-"{role="";continue}
				if i>0 {previous,_:=sccRole(tokens[i-1].Text);if previous!=""{p.Name=t.Text}}
			}
			continue
		}
		label:=sccLabel(t.Text)
		if strings.HasPrefix(strings.ToLower(t.Text),"numéro lof :"){
			sccRegistration(&r.Ref,strings.TrimSpace(t.Text[len("Numéro LOF :"):]))
		}
		if label=="boxer"{boxer=true}
		if sex:=sccSex(t.Text);sex!=""{
			if r.Sex!=""&&r.Sex!=sex{return r,errors.New("LOF Select conflicting sex")}
			r.Sex=sex
		}
		if i+1>=len(tokens){continue}
		next:=tokens[i+1].Text
		switch label{
		case "race":if strings.EqualFold(next,"Boxer"){boxer=true}else{return r,errors.New("LOF Select non-Boxer profile")}
		case "sexe":if sex:=sccSex(next);sex!=""{if r.Sex!=""&&r.Sex!=sex{return r,errors.New("LOF Select conflicting sex")};r.Sex=sex}
		case "né(e) le","né le","née le","date de naissance":r.DOB=sccDate(next)
		case "numéro lof","n° lof":sccRegistration(&r.Ref,next)
		case "robe","couleur":if len(next)<=150{r.Colour=next}
		}
	}
	if !boxer||!sireSeen||!damSeen||r.Name==""{return r,errors.New("LOF Select Boxer profile or parent labels not recognised")}
	for _,p:=range []**Ref{&r.Sire,&r.Dam}{
		if *p==nil{continue}
		ref:=*p
		if normalize(ref.Name)==""||sccLabel(ref.Name)=="inconnu"||sccLabel(ref.Name)=="non renseigné"||ref.Name=="-"{*p=nil;continue}
		if ref.ID==id||validRef(*ref)!=nil{return r,errors.New("LOF Select invalid parent reference")}
	}
	if r.Sire!=nil&&r.Dam!=nil&&refKey(r.Sire)==refKey(r.Dam){return r,errors.New("LOF Select identical sire and dam")}
	return r,validateRecord(r)
}

// Require complete, explicitly counted tables. Search results and descendant
// rows are never inferred from links in recommendations or pedigree charts.
// The recognized columns are based on the public labels; other layouts fail.
func sccRows(doc *html.Node, descendants bool)([]Ref,error){
	return sccRowsPage(doc,descendants,false)
}

func sccResultCount(doc *html.Node,descendants bool)(int,error){
	count:=-1
	for _,n:=range nodes(doc,func(n *html.Node)bool{return n.Data=="p"||n.Data=="span"||n.Data=="h2"||n.Data=="h3"||n.Data=="div"}){
		value:=nodeText(n)
		if strings.EqualFold(value,"Aucun résultat ne correspond à votre recherche")&&!descendants || descendants&&(strings.EqualFold(value,"Aucun descendant")||strings.EqualFold(value,"Aucune descendance")){
			if count>0{return -1,errors.New("LOF Select conflicting result counts")};count=0;continue
		}
		m:=sccCount.FindStringSubmatch(value)
		if descendants&&len(m)==0{m=sccLitterCount.FindStringSubmatch(value);if len(m)==0{m=sccPuppyCount.FindStringSubmatch(value)}}
		if len(m)==2{
			v,e:=strconv.Atoi(m[1]);if e!=nil||v>10000{return -1,errors.New("LOF Select result limit exceeded")}
			if count>=0&&count!=v{return -1,errors.New("LOF Select conflicting result counts")};count=v
		}
	}
	if count<0{return -1,errors.New("LOF Select result count not recognised")}
	return count,nil
}

// A page may contain only part of the advertised list. Only the descendant
// traversal may use this mode; directory matching still requires all results.
func sccRowsPage(doc *html.Node, descendants, partial bool)([]Ref,error){
	count,err:=sccResultCount(doc,descendants)
	if err!=nil{return nil,err}
	if !partial&&sccNextControl(doc)!=nil{return nil,errors.New("LOF Select paginated results; refine search")}
	var refs []Ref
	seen:=map[string]bool{}
	total,tables:=0,0
	for _,table:=range nodes(doc,func(n *html.Node)bool{return n.Data=="table"}){
		headers:=nodes(table,func(n *html.Node)bool{return n.Data=="th"})
		cols:=map[string]int{}
		for i,h:=range headers{label:=sccLabel(nodeText(h));if _,ok:=cols[label];ok{return nil,errors.New("LOF Select duplicate columns")};cols[label]=i}
		nameCol,ok:=cols["nom"];if !ok{nameCol,ok=cols["nom du chien"]}
		if !ok{continue}
		breedCol,hasBreed:=cols["race"]
		// Breed is mandatory for directory results; descendants are already
		// scoped to a verified Boxer's explicitly selected descendants panel.
		if !descendants&&!hasBreed{continue}
		tables++
		for _,row:=range nodes(table,func(n *html.Node)bool{return n.Data=="tr"}){
			cells:=nodes(row,func(n *html.Node)bool{return n.Data=="td"})
			if len(cells)==0{continue}
			if len(cells)!=len(headers){return nil,errors.New("LOF Select result columns changed")}
			total++
			if hasBreed&&!strings.EqualFold(nodeText(cells[breedCol]),"Boxer"){continue}
			ref:=Ref{Name:nodeText(cells[nameCol]),ID:sccProfileID(attr(tag(cells[nameCol],"a"),"href"),true)}
			for k,i:=range cols{
				switch k{
				case "numéro lof","n° lof","lof":sccRegistration(&ref,nodeText(cells[i]))
				case "sexe":ref.Sex=sccSex(nodeText(cells[i]))
				case "date de naissance","né(e) le","né le","née le":ref.DOB=sccDate(nodeText(cells[i]))
				}
			}
			if descendants&&!hasBreed&&registrationKey(ref)==""{return nil,errors.New("LOF Select offspring breed and LOF registration both missing")}
			if ref.ID==""{
				if descendants&&registrationKey(ref)!=""{ref.ID="registration:"+registrationKey(ref)}else{return nil,errors.New("LOF Select result lacks a verified profile link")}
			}
			if validRef(ref)!=nil||seen[ref.ID]{return nil,errors.New("LOF Select invalid or duplicate result")}
			seen[ref.ID]=true
			refs=append(refs,ref)
		}
	}
	if (total!=count&&(!partial||total>count))||tables==0&&count!=0||count>0&&total==0{return nil,errors.New("LOF Select incomplete or unrecognised result list")}
	return refs,nil
}

func sccQueries(d Dog)[]dutchQuery{
	var result []dutchQuery
	for _,reg:=range d.Registrations{
		if normalize(reg.Registry)!="lof"{continue}
		var parsed Ref
		sccRegistration(&parsed,reg.Registration)
		if parsed.Registration!=""{result=append(result,dutchQuery{parsed.Registration,true});break}
	}
	if name:=strings.TrimSpace(d.Name);len(name)>=2&&len(name)<=300{result=append(result,dutchQuery{name,false})}
	return result
}
func sccCandidates(rows []Ref,d Dog,q dutchQuery)(map[string]Ref,error){
	strong,weak:=map[string]Ref{},map[string]Ref{}
	for _,r:=range rows{
		if !poCompatible(d,r){continue}
		exact:=false
		for _,reg:=range d.Registrations{if k:=registrationKey(reg);k!=""&&k==registrationKey(r){exact=true}}
		if exact||!q.registration&&identityMatch(d,r){
			strong[r.ID]=r
		}else if sameName(d,r)&&(!q.registration||registrationKey(r)==""){
			weak[r.ID]=r
		}
	}
	if len(strong)>0{
		if len(strong)>2{return nil,errors.New("LOF Select ambiguous registration")}
		return strong,nil
	}
	if len(weak)>2||len(weak)>1&&len(d.Registrations)==0&&d.DOB==""{return nil,errors.New("LOF Select ambiguous name; supply registration or birth date")}
	return weak,nil
}

func sccOffspring(doc *html.Node,parent Record)([]Sourced,error){
	rows,e:=sccRows(doc,true);if e!=nil{return nil,e}
	return sccOffspringRows(rows,parent)
}
func sccOffspringRows(rows []Ref,parent Record)([]Sourced,error){
	var children []Sourced
	if parent.Sex!="M"&&parent.Sex!="F"&&len(rows)>0{return nil,errors.New("LOF Select selected parent sex is not known")}
	for _,ref:=range rows{
		if ref.ID==parent.ID||registrationKey(ref)!=""&&registrationKey(ref)==registrationKey(parent.Ref){return nil,errors.New("LOF Select self-referential offspring")}
		r:=Record{Ref:ref,URL:parent.URL}
		if sccSlug.MatchString(ref.ID){r.URL=sccOrigin+sccDogPath+ref.ID}
		p:=parent.Ref
		if parent.Sex=="M"{r.Sire=&p}else{r.Dam=&p}
		if e:=validateRecord(r);e!=nil{return nil,e}
		children=append(children,Sourced{Source:sccSource,Record:r})
	}
	return children,nil
}

// A disabled HTML button usually has a boolean attribute with no value.
func sccNextControl(doc *html.Node)*html.Node{
	return first(doc,func(n *html.Node)bool{
		if n.Data!="a"&&n.Data!="button"{return false}
		label:=strings.ToLower(strings.TrimSpace(nodeText(n)))
		aria:=strings.ToLower(strings.TrimSpace(attr(n,"aria-label")))
		if attr(n,"rel")!="next"&&aria!="page suivante"&&aria!="suivant"&&label!="suivant"&&label!="suivante"&&label!="voir plus"&&label!="charger plus"{return false}
		for p:=n;p!=nil;p=p.Parent{
			if attr(p,"aria-disabled")=="true"||hasClass(p,"disabled"){return false}
			for _,a:=range p.Attr{if a.Key=="disabled"||a.Key=="hidden"{return false}}
		}
		return true
	})
}

// Litter/card layouts may also link the other parent. Treat such links as
// candidates, never as offspring until the candidate's own profile proves
// a direct relationship to the selected parent.
func sccDescendantCandidates(doc *html.Node,parentID string)[]string{
	seen:=map[string]bool{}
	for _,a:=range nodes(doc,func(n *html.Node)bool{return n.Data=="a"}){
		id:=sccProfileID(attr(a,"href"),true)
		if id!=""&&id!=parentID{seen[id]=true}
	}
	out:=make([]string,0,len(seen))
	for id:=range seen{out=append(out,id)}
	sort.Strings(out)
	return out
}
func sccVerifiedChild(child,parent Record)(Sourced,bool){
	if child.ID==parent.ID{return Sourced{},false}
	matchesParent:=func(ref *Ref)bool{
		if ref==nil{return false}
		if ref.ID!=""{
			if ref.ID!=parent.ID{return false}
			return registrationKey(*ref)==""||registrationKey(parent.Ref)==""||registrationKey(*ref)==registrationKey(parent.Ref)
		}
		return registrationKey(*ref)!=""&&registrationKey(*ref)==registrationKey(parent.Ref)
	}
	sire,dam:=matchesParent(child.Sire),matchesParent(child.Dam)
	if sire==dam||sire&&parent.Sex=="F"||dam&&parent.Sex=="M"{return Sourced{},false}
	p:=parent.Ref
	if sire{p.Sex="M";child.Sire=&p}else{p.Sex="F";child.Dam=&p}
	if validateRecord(child)!=nil{return Sourced{},false}
	return Sourced{Source:sccSource,Record:child},true
}

func (s *PublicRegistry) sccLookup(ctx context.Context,d Dog,ids map[string]map[string]bool,children map[string][]Sourced)([]Sourced,error){
	if e:=s.ensureRobots(ctx);e!=nil{return nil,e}
	b,e:=newDutchBrowser(ctx,s);if e!=nil{return nil,e};defer b.close()
	candidates:=map[string]Ref{}
	for id:=range ids[sccSource]{if sccSlug.MatchString(id){candidates[id]=Ref{ID:id}}}
	seed:=""
	if s.Gate.DB!=nil{
		seed,e=sccSeed(ctx,s.Gate.DB,d.ID)
		if e!=nil{return nil,e}
		if sccSlug.MatchString(seed){candidates[seed]=Ref{ID:seed}}
	}
	if len(candidates)==0{
		for _,q:=range sccQueries(d){
			e=s.browserActionNamed(ctx,"open-search",func(c context.Context)error{return b.navigateRegistryPage(c,sccSearchPath)})
			if e!=nil{return nil,e}
			e=s.browserActionNamed(ctx,"select-"+searchAction(q.registration),func(c context.Context)error{return b.sccMode(c,q.registration)})
			if e!=nil{return nil,e}
			var rows []Ref
			e=s.browserActionNamed(ctx,searchAction(q.registration),func(c context.Context)error{var err error;rows,err=b.sccSubmit(c,q);return err})
			if e!=nil{return nil,e}
			candidates,e=sccCandidates(rows,d,q)
			if e!=nil{return nil,e}
			if len(candidates)>0{break}
		}
	}
	if len(candidates)>2{return nil,errors.New("LOF Select ambiguous profile IDs")}
	var found []Sourced
	for id:=range candidates{
		var r Record
		e=s.browserActionNamed(ctx,"open-profile",func(c context.Context)error{var err error;r,err=b.sccPage(c,id);return err})
		if e!=nil{return nil,e}
		if !poCompatible(d,r.Ref){if ids[sccSource][id]||seed==id{return nil,errors.New("LOF Select known profile conflicts with indexed identity")};continue}
		expected:=candidates[id]
		if expected.Name!=""&&(normalize(expected.Name)!=normalize(r.Name)||registrationKey(expected)!=""&&registrationKey(expected)!=registrationKey(r.Ref)||expected.DOB!=""&&expected.DOB!=r.DOB||expected.Sex!=""&&expected.Sex!=r.Sex){
			return nil,errors.New("LOF Select search result and profile disagree")
		}
		if seed==id&&!ids[sccSource][id]{
			if !sameName(d,r.Ref)&&!identityMatch(d,r.Ref){return nil,errors.New("LOF Select seed does not match the selected dog")}
			if ids!=nil{
				if ids[sccSource]==nil{ids[sccSource]=map[string]bool{}}
				ids[sccSource][id]=true
			}
		}
		if !ids[sccSource][id]&&!identityMatch(d,r.Ref)&&!(len(d.Registrations)==0&&d.DOB==""&&sameName(d,r.Ref)){continue}
		found=append(found,Sourced{Source:sccSource,Record:r})
	}
	if len(found)>1&&!refsAgree(found[0].Record.Ref,found[1].Record.Ref){return nil,errors.New("LOF Select ambiguous dog identity")}
	if children!=nil{
		for _,item:=range found{
			// A browser may currently show another candidate, so reload the
			// selected profile when necessary, then choose its own descendants.
			var current string
			if e=b.evaluate(ctx,"location.pathname",&current);e!=nil{return found,e}
			if current!=sccDogPath+item.Record.ID{
				e=s.browserActionNamed(ctx,"reopen-profile",func(c context.Context)error{_,err:=b.sccPage(c,item.Record.ID);return err})
				if e!=nil{return found,e}
			}
			parent:=item.Record
			if parent.Sex==""{parent.Sex=d.Sex}
			list,err:=s.sccCollectOffspring(ctx,b,parent)
			children[item.Record.ID]=list
			if err!=nil{return found,fmt.Errorf("LOF Select descendants: %w",err)}
		}
	}
	return found,nil
}
