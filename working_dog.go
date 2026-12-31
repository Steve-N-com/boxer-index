package main

// Working-Dog is an experimental, permission-gated public-interface adapter.
// The documented fields are supported; unrecognised pages, access controls,
// pagination and ambiguous identities fail closed rather than being crawled.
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

	"golang.org/x/net/html"
)

const wdSource = "working-dog"
const wdOrigin = "https://en.working-dog.com"
const wdDetails = "/dogs-details/"
const wdSecondSuffix = "~second"

var wdSlug = regexp.MustCompile(`^[\pL\pN][\pL\pN._~-]{0,180}$`)
var wdRegistrationPattern = regexp.MustCompile(`(?i)^([\pL][\pL\pN./-]{0,29})\s+([\pL\pN][\pL\pN/ .-]{0,69})$`)
var wdCount = regexp.MustCompile(`(?i)^([0-9]+)\s+(?:dogs?|results?|offspring|hunde|treffer|nachkommen)$`)

// A published numeric dog ID identifies the profile independently of its
// human-readable slug. Preserve the observed slug for ordinary navigation.
func wdPathID(raw string, relative bool) string {
	u,e:=url.Parse(strings.TrimSpace(raw))
	if e!=nil || u.User!=nil || u.Opaque!="" || u.RawQuery!="" || u.ForceQuery || u.Fragment!="" || u.RawPath!="" {return ""}
	if u.Host=="" && u.Scheme=="" {
		if !relative{return ""}
	}else if u.Scheme!="https" || (u.Host!="en.working-dog.com" && u.Host!="www.working-dog.com" && u.Host!="working-dog.com"){return ""}
	if !strings.HasPrefix(u.Path,wdDetails){return ""}
	id:=strings.TrimPrefix(u.Path,wdDetails)
	parts:=strings.Split(id,"/")
	if len(parts)!=2 || !numericID.MatchString(parts[0]) || !wdSlug.MatchString(parts[1]) || strings.HasSuffix(parts[1],wdSecondSuffix){return ""}
	return id
}
func wdBaseID(id string)string{
	id=strings.TrimSuffix(id,wdSecondSuffix)
	return wdPathID(wdDetails+id,true)
}
func wdStableID(id string)string{
	if id=wdBaseID(id);id!=""{return strings.SplitN(id,"/",2)[0]};return ""
}
func wdProfileURL(id string)string{
	id=wdBaseID(id);if id==""{return ""}
	return wdOrigin+(&url.URL{Path:wdDetails+id}).EscapedPath()
}
func wdAnchor(id string,known map[string]bool)bool{
	stable:=wdStableID(id);if stable==""{return false}
	for candidate:=range known{if wdStableID(candidate)==stable{return true}}
	return false
}
func wdSharedProfile(a,b Sourced)bool{
	if a.Source!=wdSource||b.Source!=wdSource{return false}
	x,y:=a.Record.Ref,b.Record.Ref
	return wdStableID(x.ID)!=""&&wdStableID(x.ID)==wdStableID(y.ID)&&normalize(x.Name)==normalize(y.Name)&&x.DOB!=""&&x.DOB==y.DOB&&x.Sex!=""&&x.Sex==y.Sex
}

func wdSeed(ctx context.Context,q querier,dogID int64)(string,error){
	var id string
	e:=q.QueryRowContext(ctx,"SELECT source_id FROM registry_seeds WHERE dog_id=$1 AND source=$2",dogID,wdSource).Scan(&id)
	if errors.Is(e,sql.ErrNoRows){return "",nil};return id,e
}
func wdLabel(value string)string{
	value=strings.ToLower(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value),":")))
	switch value{
	case "breed","rasse":return "breed"
	case "sex","gender","geschlecht":return "sex"
	case "date of birth","whelping date","birth date","geburtsdatum","wurftag","geboren":return "dob"
	case "studbook number","studbook no.","registration number","zuchtbuchnummer","zb-nr.","zuchtbuch-nr.":return "registration"
	case "2nd studbook number","second studbook number","second registration number","2. zuchtbuchnummer","zweite zuchtbuchnummer":return "second"
	case "colour","color","coat colour","farbe","fellfarbe":return "colour"
	case "sire","father","vater":return "sire"
	case "dam","mother","mutter":return "dam"
	case "name","dog name","name of dog","hundename","hund":return "name"
	}
	return ""
}
func wdSex(value string)string{
	switch strings.ToLower(strings.TrimSpace(value)){case "rüde","male","m","♂":return "M";case "hündin","female","f","♀":return "F"};return ""
}
func wdBoxer(value string)bool{
	switch normalize(value){case "boxer","deutscherboxer","germanboxer":return true};return false
}
func wdRegistration(ref *Ref,value string){
	value=strings.TrimSpace(value)
	// The provider documents a studbook abbreviation followed by its
	// number (including R/Ü and foreign registry prefixes). Only explicitly
	// labelled studbook fields go through this parser, not chip or litter IDs.
	m:=wdRegistrationPattern.FindStringSubmatch(value)
	if len(m)==3 && strings.ContainsAny(m[2],"0123456789") {
		ref.Registry=strings.ToUpper(m[1]);ref.Registration=strings.TrimSpace(m[2]);return
	}
	registration(ref,value)
}
func wdFields(doc *html.Node)(map[string]*html.Node,error){
	fields:=map[string]*html.Node{}
	set:=func(label string,n *html.Node)error{
		if label==""{return nil}
		if old:=fields[label];old!=nil&&nodeText(old)!=nodeText(n){return fmt.Errorf("Working-Dog conflicting %s fields",label)}
		fields[label]=n;return nil
	}
	for _,row:=range nodes(doc,func(n *html.Node)bool{return n.Data=="tr"}){
		cells:=ukRowCells(row)
		if len(cells)==2{if e:=set(wdLabel(nodeText(cells[0])),cells[1]);e!=nil{return nil,e}}
	}
	for _,term:=range nodes(doc,func(n *html.Node)bool{return n.Data=="dt"}){
		for n:=term.NextSibling;n!=nil;n=n.NextSibling{
			if n.Type!=html.ElementNode{continue}
			if n.Data=="dd"{if e:=set(wdLabel(nodeText(term)),n);e!=nil{return nil,e}}
			break
		}
	}
	return fields,nil
}
func wdParent(n *html.Node,sex string)(*Ref,error){
	value:=nodeText(n)
	switch strings.ToLower(value){case "","-","unknown","not recorded","unbekannt","nicht bekannt":return nil,nil}
	var p Ref
	p.Sex=sex
	for _,a:=range nodes(n,func(n *html.Node)bool{return n.Data=="a"}){
		if id:=wdPathID(attr(a,"href"),true);id!=""{
			if p.ID!=""&&p.ID!=id{return nil,errors.New("Working-Dog ambiguous parent links")}
			p.ID,p.Name=id,nodeText(a)
		}
	}
	if p.Name==""{p.Name=value}
	if e:=validRef(p);e!=nil{return nil,e}
	return &p,nil
}

// Preserve the two explicitly published registration numbers as separate
// source observations of the same stable numeric Working-Dog identity.
// This fits the existing one-registration-per-observation storage and lets
// the normal conflict review reject contradictory national numbers.
func wdProfile(doc *html.Node,id string)([]Record,error){
	id=wdBaseID(id)
	if id==""{return nil,errors.New("invalid Working-Dog profile URL")}
	f,e:=wdFields(doc);if e!=nil{return nil,e}
	value:=func(k string)string{return nodeText(f[k])}
	r:=Record{Ref:Ref{ID:id,Name:nodeText(tag(doc,"h1")),DOB:expoDate(value("dob")),Sex:wdSex(value("sex"))},Colour:value("colour"),URL:wdProfileURL(id)}
	if name:=value("name");name!=""{
		if r.Name!=""&&normalize(name)!=normalize(r.Name){return nil,errors.New("Working-Dog conflicting dog names")}
		r.Name=name
	}
	if !wdBoxer(value("breed"))||r.Name==""||r.DOB==""||r.Sex==""||f["sire"]==nil||f["dam"]==nil{
		return nil,errors.New("Working-Dog Boxer identity or direct parent fields not recognised")
	}
	wdRegistration(&r.Ref,value("registration"))
	var second Ref;wdRegistration(&second,value("second"))
	if r.Registration==""&&second.Registration!=""{r.Registry,r.Registration=second.Registry,second.Registration;second=Ref{}}
	r.Sire,e=wdParent(f["sire"],"M");if e!=nil{return nil,e}
	r.Dam,e=wdParent(f["dam"],"F");if e!=nil{return nil,e}
	for _,p:=range []*Ref{r.Sire,r.Dam}{if p!=nil&&wdStableID(p.ID)!=""&&wdStableID(p.ID)==wdStableID(id){return nil,errors.New("Working-Dog self-referential parent")}}
	if r.Sire!=nil&&r.Dam!=nil&&refKey(r.Sire)==refKey(r.Dam){return nil,errors.New("Working-Dog identical parents")}
	if e=validateRecord(r);e!=nil{return nil,e}
	records:=[]Record{r}
	if registrationKey(second)!=""&&registrationKey(second)!=registrationKey(r.Ref){
		alt:=r;alt.ID=id+wdSecondSuffix;alt.Registry,alt.Registration=second.Registry,second.Registration
		if e=validateRecord(alt);e!=nil{return nil,e}
		records=append(records,alt)
	}
	return records,nil
}

type wdResult struct{ Ref; Second Ref }
func wdRows(doc *html.Node,offspring bool)([]wdResult,error){
	count:=-1
	for _,n:=range nodes(doc,func(n *html.Node)bool{return n.Data=="p"||n.Data=="span"||n.Data=="h2"||n.Data=="h3"||n.Data=="div"}){
		value:=nodeText(n)
		var total int;valid:=false
		if m:=wdCount.FindStringSubmatch(value);len(m)==2{
			var e error;total,e=strconv.Atoi(m[1]);if e!=nil||total>500{return nil,errors.New("Working-Dog result limit exceeded")};valid=true
		}
		switch strings.ToLower(value){
		case "no results","no dogs found","keine hunde gefunden","keine treffer":if !offspring{total,valid=0,true}
		case "no offspring","no progeny","keine nachkommen":if offspring{total,valid=0,true}
		}
		if valid{if count>=0&&count!=total{return nil,errors.New("Working-Dog conflicting result counts")};count=total}
	}
	if count<0{return nil,errors.New("Working-Dog result count not recognised")}
	if first(doc,func(n *html.Node)bool{
		if n.Data!="a"&&n.Data!="button"{return false}
		label:=strings.ToLower(strings.TrimSpace(nodeText(n)))
		return (strings.EqualFold(attr(n,"rel"),"next")||strings.EqualFold(attr(n,"aria-label"),"Next page")||label=="next"||label=="weiter"||label=="nächste seite")&&attr(n,"aria-disabled")!="true"&&attr(n,"disabled")==""&&!hasClass(n,"disabled")
	})!=nil{return nil,errors.New("Working-Dog paginated results; refine search")}
	var out []wdResult
	seen:=map[string]bool{}
	total,tables:=0,0
	for _,table:=range nodes(doc,func(n *html.Node)bool{return n.Data=="table"}){
		var header []*html.Node
		for _,row:=range nodes(table,func(n *html.Node)bool{return n.Data=="tr"}){
			cells:=ukRowCells(row);if len(cells)>0&&cells[0].Data=="th"{header=cells;break}
		}
		cols:=map[string]int{}
		for i,c:=range header{if key:=wdLabel(nodeText(c));key!=""{if _,ok:=cols[key];ok{return nil,errors.New("Working-Dog duplicate result columns")};cols[key]=i}}
		nameCol,ok:=cols["name"];if !ok{continue}
		breedCol,hasBreed:=cols["breed"]
		if !hasBreed{continue}
		tables++
		for _,row:=range nodes(table,func(n *html.Node)bool{return n.Data=="tr"}){
			cells:=ukRowCells(row);if len(cells)==0||cells[0].Data=="th"{continue}
			if len(cells)!=len(header){return nil,errors.New("Working-Dog result row changed")}
			total++
			if hasBreed&&!wdBoxer(nodeText(cells[breedCol])){continue}
			a:=tag(cells[nameCol],"a")
			r:=wdResult{Ref:Ref{ID:wdPathID(attr(a,"href"),true),Name:nodeText(cells[nameCol])}}
			for k,i:=range cols{
				switch k{case "dob":r.DOB=expoDate(nodeText(cells[i]));case "sex":r.Sex=wdSex(nodeText(cells[i]));case "registration":wdRegistration(&r.Ref,nodeText(cells[i]));case "second":wdRegistration(&r.Second,nodeText(cells[i]))}
			}
			if r.ID==""||validRef(r.Ref)!=nil||seen[wdStableID(r.ID)]{return nil,errors.New("Working-Dog invalid or duplicate profile result")}
			seen[wdStableID(r.ID)]=true
			out=append(out,r)
		}
	}
	if count!=total||tables==0&&count!=0{return nil,errors.New("Working-Dog incomplete or unrecognised results")}
	return out,nil
}
func wdQueries(d Dog)[]dutchQuery{
	var q []dutchQuery
	for _,r:=range d.Registrations{
		if registrationKey(r)!=""{q=append(q,dutchQuery{strings.TrimSpace(r.Registry+" "+r.Registration),true});if len(q)==2{break}}
	}
	if name:=strings.TrimSpace(d.Name);len(name)>=2&&len(name)<=300{q=append(q,dutchQuery{name,false})}
	return q
}
func wdRegMatch(d Dog,r Ref)bool{
	for _,reg:=range d.Registrations{if k:=registrationKey(reg);k!=""&&k==registrationKey(r){return true}}
	return false
}
func wdCandidates(rows []wdResult,d Dog,q dutchQuery)([]wdResult,error){
	var strong,weak []wdResult
	for _,r:=range rows{
		if !compatible(d,r.Ref){continue}
		if wdRegMatch(d,r.Ref)||wdRegMatch(d,r.Second)||identityMatch(d,r.Ref){strong=append(strong,r);continue}
		if sameName(d,r.Ref){weak=append(weak,r)}
	}
	if len(strong)>0{if len(strong)>1{return nil,errors.New("Working-Dog ambiguous registration or date of birth")};return strong,nil}
	// A registration search can return a name-only result card. Verify its
	// full profile before using it. Never follow unrelated names.
	if len(weak)>2||len(weak)>1&&len(d.Registrations)==0&&d.DOB==""{return nil,errors.New("Working-Dog ambiguous name; supply registration or birth date")}
	return weak,nil
}
func wdProfileCompatible(d Dog,records []Record)bool{
	if len(records)==0{return false}
	for _,r:=range records{if !poCompatible(d,r.Ref){return false}}
	return true
}
func wdProfileMatch(d Dog,records []Record,ids map[string]map[string]bool)bool{
	if !wdProfileCompatible(d,records){return false}
	for _,r:=range records{if matches(d,r.Ref,wdSource,ids){return true}}
	return len(d.Registrations)==0&&d.DOB==""&&sameName(d,records[0].Ref)
}
func wdOffspring(doc *html.Node,parent Record)([]Sourced,error){
	rows,e:=wdRows(doc,true);if e!=nil{return nil,e}
	if len(rows)>0&&parent.Sex!="M"&&parent.Sex!="F"{return nil,errors.New("Working-Dog parent sex unknown")}
	var children []Sourced
	for _,row:=range rows{
		if wdStableID(row.ID)==wdStableID(parent.ID)||refsAgree(row.Ref,parent.Ref){return nil,errors.New("Working-Dog self-referential offspring")}
		if row.DOB!=""&&parent.DOB!=""&&row.DOB<=parent.DOB{return nil,errors.New("Working-Dog offspring date contradicts selected parent")}
		r:=Record{Ref:row.Ref,URL:wdProfileURL(row.ID)}
		p:=parent.Ref;if parent.Sex=="M"{r.Sire=&p}else{r.Dam=&p}
		if e=validateRecord(r);e!=nil{return nil,e}
		children=append(children,Sourced{Source:wdSource,Record:r,LookupURL:parent.URL})
	}
	return children,nil
}

func (s *PublicRegistry) wdLookup(ctx context.Context,d Dog,ids map[string]map[string]bool,children map[string][]Sourced)([]Sourced,error){
	if e:=s.ensureRobots(ctx);e!=nil{return nil,e}
	b,e:=newDutchBrowser(ctx,s);if e!=nil{return nil,e};defer b.close()
	candidates:=map[string]wdResult{}
	for id:=range ids[wdSource]{if base:=wdBaseID(id);base!=""{k:=wdStableID(base);if old,ok:=candidates[k];!ok||base<old.ID{candidates[k]=wdResult{Ref:Ref{ID:base}}}}}
	seed:=""
	if s.Gate.DB!=nil{
		seed,e=wdSeed(ctx,s.Gate.DB,d.ID);if e!=nil{return nil,e}
		if base:=wdBaseID(seed);base!=""{candidates[wdStableID(base)]=wdResult{Ref:Ref{ID:base}}}
	}
	var found []Record
	load:=func(candidates map[string]wdResult)([]Record,error){
		var found []Record
		keys:=make([]string,0,len(candidates));for k:=range candidates{keys=append(keys,k)};sort.Strings(keys)
		if len(keys)>2{return nil,errors.New("Working-Dog ambiguous profile IDs")}
		for _,k:=range keys{
			expected:=candidates[k];id:=expected.ID
			var records []Record
			if e:=s.browserActionNamed(ctx,"open-profile",func(c context.Context)error{var err error;records,err=b.wdPage(c,id);return err});e!=nil{return nil,e}
			r:=records[0]
			if expected.Name!=""&&(!sameName(Dog{Name:expected.Name,DOB:expected.DOB,Sex:expected.Sex},r.Ref)){return nil,errors.New("Working-Dog result and profile disagree")}
			for _,expectedReg:=range []Ref{expected.Ref,expected.Second}{
				if registrationKey(expectedReg)==""{continue}
				ok:=false;for _,p:=range records{if registrationKey(expectedReg)==registrationKey(p.Ref){ok=true}}
				if !ok{return nil,errors.New("Working-Dog result registration and profile disagree")}
			}
			if seed!=""&&wdStableID(seed)==wdStableID(id)&&!wdAnchor(id,ids[wdSource]){
				if !wdProfileCompatible(d,records)||!sameName(d,r.Ref)&&!wdProfileMatch(d,records,ids){return nil,errors.New("Working-Dog seed does not match the selected dog")}
				if ids!=nil{if ids[wdSource]==nil{ids[wdSource]=map[string]bool{}};ids[wdSource][id]=true}
			}
			if !wdProfileMatch(d,records,ids){
				if wdAnchor(id,ids[wdSource]){if len(found)>0{return nil,errors.New("Working-Dog multiple compatible profiles")};found=records;continue}
				continue
			}
			if len(found)>0{return nil,errors.New("Working-Dog multiple compatible profiles; refine identity")}
			found=records
		}
		return found,nil
	}
	if len(candidates)>0{
		found,e=load(candidates);if e!=nil{return nil,e}
	}else{
		for _,q:=range wdQueries(d){
			if e=s.browserActionNamed(ctx,"open-home",func(c context.Context)error{return b.navigateRegistryPage(c,"/")});e!=nil{return nil,e}
			if e=s.browserActionNamed(ctx,"open-search",func(c context.Context)error{return b.wdOpenSearch(c)});e!=nil{return nil,e}
			var rows []wdResult
			available:=false
			if e=s.browserActionNamed(ctx,searchAction(q.registration),func(c context.Context)error{var err error;rows,available,err=b.wdSubmit(c,q);return err});e!=nil{return nil,e}
			if !available{continue}
			result,e:=wdCandidates(rows,d,q);if e!=nil{return nil,e}
			candidates=map[string]wdResult{};for _,r:=range result{candidates[wdStableID(r.ID)]=r}
			found,e=load(candidates);if e!=nil{return nil,e};if len(found)>0{break}
		}
	}
	var out []Sourced
	for _,r:=range found{out=append(out,Sourced{Source:wdSource,Record:r})}
	if len(found)>0&&!wdProfileCompatible(d,found){return out,errors.New("Working-Dog known profile conflicts with indexed identity")}
	if children==nil||len(found)==0{return out,nil}
	parent:=found[0]
	var current string
	if e=b.evaluate(ctx,"location.pathname",&current);e!=nil{return out,e}
	if current!=wdDetails+wdBaseID(parent.ID){
		if e=s.browserActionNamed(ctx,"reopen-profile",func(c context.Context)error{_,err:=b.wdPage(c,parent.ID);return err});e!=nil{return out,e}
	}
	var doc *html.Node
	if e=s.browserActionNamed(ctx,"open-offspring",func(c context.Context)error{var err error;doc,err=b.wdDescendants(c,parent.ID);return err});e!=nil{return out,e}
	list,e:=wdOffspring(doc,parent);if e!=nil{return out,e}
	children[parent.ID]=list
	return out,nil
}
