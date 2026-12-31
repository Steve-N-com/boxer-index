package main

// Experimental, permission-gated adapter. The browser uses ordinary public
// controls only. Unrecognised markup fails closed; never infer a relationship
// from the order of arbitrary pedigree links or crawl an entire breed.
import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

const pedigreeOnlineSource = "pedigree-online"
const pedigreeOnlineOrigin = "https://dogs.pedigreeonline.com"
const pedigreeOnlineDirectory = "/directory"

var pedigreeOnlineID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,180}-[A-Za-z0-9]{8}$`)

func pedigreeOnlinePath(raw string, relative bool) (string, string) {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return "", ""
	}
	if u.Scheme == "" && u.Host == "" {
		if !relative {
			return "", ""
		}
	} else if u.Scheme != "https" || u.Host != "dogs.pedigreeonline.com" {
		return "", ""
	}
	parts := strings.Split(u.Path, "/")
	if len(parts) != 3 || parts[0] != "" || !pedigreeOnlineID.MatchString(parts[1]) {
		return "", ""
	}
	switch parts[2] {
	case "pedigree", "offspring", "progeny":
		return parts[1], parts[2]
	}
	return "", ""
}

func poLabel(n *html.Node) string {
	return strings.ToLower(strings.TrimSpace(strings.TrimSuffix(nodeText(n), ":")))
}

// Recognise explicitly labelled fields. Conflicting duplicate labels and
// unlabeled pedigree chart cells are not interpreted as direct parents.
func poFields(doc *html.Node) (map[string]*html.Node, error) {
	out := map[string]*html.Node{}
	set := func(k, v *html.Node) error {
		label := poLabel(k)
		if old := out[label]; old != nil && nodeText(old) != nodeText(v) {
			return fmt.Errorf("Pedigree Online conflicting field %q", label)
		}
		out[label] = v
		return nil
	}
	for _, row := range nodes(doc, func(n *html.Node) bool { return n.Data == "tr" }) {
		var cells []*html.Node
		for n := row.FirstChild; n != nil; n = n.NextSibling {
			if n.Type == html.ElementNode && (n.Data == "th" || n.Data == "td") { cells = append(cells, n) }
		}
		if len(cells) == 2 && poKnownLabel(poLabel(cells[0])) {
			if e := set(cells[0], cells[1]); e != nil { return nil, e }
		}
	}
	for _, term := range nodes(doc, func(n *html.Node) bool { return n.Data == "dt" }) {
		if !poKnownLabel(poLabel(term)) { continue }
		for n := term.NextSibling; n != nil; n = n.NextSibling {
			if n.Type == html.ElementNode {
				if n.Data == "dd" { if e := set(term, n); e != nil { return nil, e } }
				break
			}
		}
	}
	return out, nil
}
func poKnownLabel(v string) bool {
	switch v {
	case "breed", "registry number", "registration number", "date of birth", "sex", "gender", "colour", "color", "sire", "dam":
		return true
	}
	return false
}
func poRef(a *html.Node) *Ref {
	id, kind := pedigreeOnlinePath(attr(a, "href"), true)
	if kind != "pedigree" { return nil }
	r := &Ref{ID: id, Name: nodeText(a)}
	if validRef(*r) != nil { return nil }
	return r
}
func poProfile(doc *html.Node, id string) (Record, error) {
	if !pedigreeOnlineID.MatchString(id) { return Record{}, errors.New("invalid Pedigree Online profile ID") }
	f, e := poFields(doc)
	if e != nil { return Record{}, e }
	value := func(keys ...string) string {
		for _, k := range keys { if v := nodeText(f[k]); v != "" { return v } }
		return ""
	}
	r := Record{Ref: Ref{ID: id, Name: nodeText(tag(doc, "h1")), DOB: registryDate(value("date of birth")), Sex: registrySex(value("sex", "gender"))}, Colour: value("colour", "color"), URL: pedigreeOnlineOrigin + "/" + id + "/pedigree"}
	registration(&r.Ref, value("registry number", "registration number"))
	if !strings.EqualFold(value("breed"), "Boxer") || r.Sex == "" || r.Name == "" {
		return r, errors.New("Pedigree Online Boxer identity fields not recognised")
	}
	for _, role := range []struct{ label, sex string; dst **Ref }{{"sire","M",&r.Sire},{"dam","F",&r.Dam}} {
		n := f[role.label]
		if n == nil { return r, errors.New("Pedigree Online direct parent fields not recognised") }
		switch strings.ToLower(nodeText(n)) {
		case "", "unknown", "not recorded", "-":
			continue
		}
		links := nodes(n, func(n *html.Node) bool { return n.Data == "a" })
		if len(links) != 1 { return r, errors.New("Pedigree Online ambiguous direct parent") }
		p := poRef(links[0])
		if p == nil || p.ID == id { return r, errors.New("Pedigree Online invalid direct parent link") }
		p.Sex = role.sex
		*role.dst = p
	}
	if r.Sire!=nil && r.Dam!=nil && r.Sire.ID==r.Dam.ID { return r, errors.New("Pedigree Online identical sire and dam") }
	return r, validateRecord(r)
}

var poResultCount = regexp.MustCompile(`(?i)^([0-9]+) (?:results?|offspring|dogs? found)$`)

// Require an explicit complete result count and named table columns. Refuse
// pagination, unrecognised empty states, or any result lacking a profile URL.
func poResultRows(doc *html.Node) ([]Ref, error) {
	count := -1
	for _, n := range nodes(doc, func(n *html.Node) bool { return n.Data == "p" || n.Data == "span" || n.Data == "h2" || n.Data == "h3" || n.Data == "div" }) {
		if m := poResultCount.FindStringSubmatch(nodeText(n)); len(m) == 2 {
			var v int
			if _, e := fmt.Sscanf(m[1], "%d", &v); e != nil || v > 10000 { return nil, errors.New("Pedigree Online result count exceeded") }
			if count >= 0 && count != v { return nil, errors.New("Pedigree Online conflicting result counts") }
			count = v
		}
	}
	if count < 0 { return nil, errors.New("Pedigree Online result count not recognised") }
	if first(doc, func(n *html.Node) bool {
		return (n.Data == "a" || n.Data == "button") && (strings.EqualFold(attr(n,"rel"),"next") || strings.EqualFold(attr(n,"aria-label"),"next page") || strings.EqualFold(nodeText(n),"Next")) && attr(n,"aria-disabled") != "true" && !hasClass(n,"disabled")
	}) != nil { return nil, errors.New("Pedigree Online paginated results; refine search") }
	var refs []Ref
	tables := 0
	for _, table := range nodes(doc, func(n *html.Node) bool { return n.Data == "table" }) {
		headers := nodes(table, func(n *html.Node) bool { return n.Data == "th" })
		cols := map[string]int{}
		for i,h := range headers {
			label:=poLabel(h)
			if _,exists:=cols[label];exists { return nil,errors.New("Pedigree Online duplicate result columns") }
			cols[label]=i
		}
		name, ok := cols["name"]
		if !ok { name,ok = cols["registered name"] }
		breed, boxer := cols["breed"]
		if !ok || !boxer { continue }
		tables++
		for _, row := range nodes(table, func(n *html.Node) bool { return n.Data == "tr" }) {
			cells := nodes(row, func(n *html.Node) bool { return n.Data == "td" })
			if len(cells)==0 { continue }
			if len(cells)!=len(headers) { return nil, errors.New("Pedigree Online result columns changed") }
			p := poRef(tag(cells[name],"a"))
			if p == nil { return nil, errors.New("Pedigree Online invalid result profile link") }
			for k, i := range cols {
				switch k {
				case "registry number", "registration number": registration(p, nodeText(cells[i]))
				case "date of birth": p.DOB = registryDate(nodeText(cells[i]))
				case "sex","gender": p.Sex = registrySex(nodeText(cells[i]))
				}
			}
			if !strings.EqualFold(nodeText(cells[breed]), "Boxer") { p.Name = "" }
			refs = append(refs,*p)
		}
	}
	if tables != 1 || len(refs) != count { return nil, errors.New("Pedigree Online search results incomplete or unrecognised") }
	var boxers []Ref
	seen := map[string]bool{}
	for _,r := range refs {
		if r.Name == "" { continue }
		if seen[r.ID] { return nil, errors.New("Pedigree Online duplicate result profile") }
		seen[r.ID]=true
		boxers=append(boxers,r)
	}
	return boxers,nil
}

func poCompatible(d Dog, r Ref) bool {
	if !compatible(d,r) { return false }
	for _, reg := range d.Registrations {
		if normalize(reg.Registry)==normalize(r.Registry) && reg.NumberDifferent(r) { return false }
	}
	return true
}

func poCandidates(rows []Ref,d Dog,registrationOnly bool) (map[string]Ref,error) {
	strong, weak := map[string]Ref{},map[string]Ref{}
	for _,r := range rows {
		if !poCompatible(d,r) { continue }
		exact := false
		for _,reg := range d.Registrations { if k:=registrationKey(reg); k!="" && k==registrationKey(r) { exact=true } }
		if exact || !registrationOnly && identityMatch(d,r) { strong[r.ID]=r } else if !registrationOnly && normalize(d.Name)==normalize(r.Name) { weak[r.ID]=r }
	}
	if len(strong)>0 {
		if len(strong)>2 { return nil, errors.New("Pedigree Online ambiguous registration") }
		return strong,nil
	}
	if len(weak)>2 || len(weak)>1 && len(d.Registrations)==0 && d.DOB=="" { return nil, errors.New("Pedigree Online ambiguous name") }
	return weak,nil
}

func poOffspring(doc *html.Node, parent Record) ([]Sourced,error) {
	rows,e := poResultRows(doc)
	if e!=nil { return nil,e }
	var out []Sourced
	for _,ref := range rows {
		if ref.ID==parent.ID || registrationKey(ref)!="" && registrationKey(ref)==registrationKey(parent.Ref) { return nil,errors.New("Pedigree Online self-referential offspring") }
		r := Record{Ref:ref,URL:pedigreeOnlineOrigin+"/"+ref.ID+"/pedigree"}
		p:=parent.Ref
		switch parent.Sex { case "M":r.Sire=&p;case "F":r.Dam=&p;default:return nil,errors.New("Pedigree Online unknown parent sex") }
		if e=validateRecord(r); e!=nil { return nil,e }
		out=append(out,Sourced{Source:pedigreeOnlineSource,Record:r})
	}
	return out,nil
}

// Only an actual, explicitly labeled offspring link belonging to this dog is
// used. Do not guess its endpoint or scan the directory for names of parents.
func poOffspringPath(doc *html.Node,id string) (string,error) {
	path:=""
	for _,a:=range nodes(doc,func(n *html.Node)bool{return n.Data=="a"}) {
		label:=poLabel(a)
		if label!="offspring" && label!="progeny" {continue}
		found,kind:=pedigreeOnlinePath(attr(a,"href"),true)
		if found!=id || kind!="offspring" && kind!="progeny" {continue}
		p:="/"+id+"/"+kind
		if path!="" && path!=p{return "",errors.New("Pedigree Online ambiguous offspring link")}
		path=p
	}
	if path=="" {return "",errors.New("Pedigree Online offspring link not recognised")}
	return path,nil
}

func (s *PublicRegistry) poLookup(ctx context.Context,d Dog,ids map[string]map[string]bool,children map[string][]Sourced)([]Sourced,error){
	if e:=s.ensureRobots(ctx); e!=nil{return nil,e}
	b,e:=newDutchBrowser(ctx,s)
	if e!=nil{return nil,e}
	defer b.close()
	candidates:=map[string]Ref{}
	for id:=range ids[pedigreeOnlineSource] {
		if pedigreeOnlineID.MatchString(id){candidates[id]=Ref{ID:id}}
	}
	if len(candidates)==0{
		registrationUnavailable:=false
		for _,q:=range poQueries(d){
			if q.registration && registrationUnavailable {continue}
			var doc *html.Node
			e=s.browserActionNamed(ctx,"open-search",func(c context.Context)error{return b.navigateRegistryPage(c,pedigreeOnlineDirectory)})
			if e!=nil{return nil,e}
			missingRegistration:=false
			e=s.browserActionNamed(ctx,searchAction(q.registration),func(c context.Context)error{
				var err error
				doc,err=b.poSearch(c,q)
				if errors.Is(err,errPORegistrationControl){missingRegistration=true;return nil}
				return err
			})
			if missingRegistration && e==nil{registrationUnavailable=true;logger(ctx).Warn("registration search control unavailable; trying name search","source",pedigreeOnlineSource);continue}
			if e!=nil{return nil,e}
			candidates,e=poCandidatesFromDoc(doc,d,q.registration)
			if e!=nil{return nil,e}
			if len(candidates)>0{break}
		}
	}
	if len(candidates)>2{return nil,errors.New("Pedigree Online multiple profile IDs; review identity")}
	var found []Sourced
	var profiles=map[string]*html.Node{}
	for id:=range candidates {
		var doc *html.Node
		e=s.browserActionNamed(ctx,"open-profile",func(c context.Context)error{var err error;doc,err=b.poPage(c,"/"+id+"/pedigree");return err})
		if e!=nil{return nil,e}
		r,e:=poProfile(doc,id)
		if e!=nil{return nil,e}
		if !poCompatible(d,r.Ref){
			if ids[pedigreeOnlineSource][id] { return nil, errors.New("Pedigree Online known profile conflicts with indexed identity") }
			continue
		}
		expected:=candidates[id]
		if expected.Name!="" && (normalize(expected.Name)!=normalize(r.Name) || registrationKey(expected)!="" && registrationKey(expected)!=registrationKey(r.Ref) || expected.DOB!="" && expected.DOB!=r.DOB || expected.Sex!="" && expected.Sex!=r.Sex) {return nil,errors.New("Pedigree Online search result disagrees with profile")}
		if !ids[pedigreeOnlineSource][id] && !identityMatch(d,r.Ref) && !(len(d.Registrations)==0 && d.DOB=="" && sameName(d,r.Ref)){continue}
		found=append(found,Sourced{Source:pedigreeOnlineSource,Record:r})
		profiles[id]=doc
	}
	if len(found)>1 {
		for i:=1;i<len(found);i++{if !refsAgree(found[0].Record.Ref,found[i].Record.Ref){return nil,errors.New("Pedigree Online ambiguous profile identity")}}
	}
	if children!=nil{
		for _,item:=range found{
			path,e:=poOffspringPath(profiles[item.Record.ID],item.Record.ID)
			if e!=nil{return found,e}
			var doc *html.Node
			e=s.browserActionNamed(ctx,"open-offspring",func(c context.Context)error{var err error;doc,err=b.poPage(c,path);return err})
			if e!=nil{return found,e}
			list,e:=poOffspring(doc,item.Record)
			if e!=nil{return found,e}
			children[item.Record.ID]=list
		}
	}
	return found,nil
}
func poCandidatesFromDoc(doc *html.Node,d Dog,reg bool)(map[string]Ref,error){
	rows,e:=poResultRows(doc)
	if e!=nil{return nil,e}
	return poCandidates(rows,d,reg)
}

func poQueries(d Dog) []dutchQuery {
	var queries []dutchQuery
	for _,reg:=range d.Registrations{
		value:=strings.TrimSpace(strings.ToUpper(reg.Registry)+" "+reg.Registration)
		if registrationKey(reg)!="" && len(value)<=100{
			queries=append(queries,dutchQuery{value,true})
			if len(queries)>=3 {break}
		}
	}
	if name:=strings.TrimSpace(d.Name);len(name)>=2&&len(name)<=300{
		queries=append(queries,dutchQuery{name,false})
	}
	return queries
}
