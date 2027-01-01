package main

// AFBoxer publishes small, public stud, litter and mating lists. These are
// server-rendered; no account, browser automation, images or breeder contact
// details are needed. Cache only parsed dog facts in memory and hand the worker
// only the requested dog and verified direct children, not the entire list.
import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const afSource = "afboxer"
const afOrigin = "https://www.afboxer.com"
const afStuds = "/Repertoire-Etalons/affiche_etalons.php"
const afLitters = "/Chiots/affiche_portee.php"

type afPage struct {
	records []Record
	until   time.Time
}

var (
	afStudLine = regexp.MustCompile(`(?i)^(.+?)\s+([0-9]{5,6}(?:/[0-9]{1,6})?)\s*\([0-9]+\s+ans?\)`)
	afPrefix = regexp.MustCompile(`(?i)^(?:\s*\((?:[ABC]|SP[D]?[0-4]|[ABC],\s*SP[D]?[0-4])\)\s*|\s*(?:MCH|CH)\.?\s+|\s*(?:MCH|CH)\.\s*)+`)
	afHealth = regexp.MustCompile(`(?i)\s+(?:\[AS[0-9]|AS[0-9](?:/PS[0-9])?|SP[D]?[0-4]|\(Cot\.|Cotation\s|IS=).*$`)
	afNumber = regexp.MustCompile(`(?i)^(.*?)\s+(?:(LOF)\s+)?([0-9]+(?:\s*/\s*[0-9]+)?)$`)
	afExplicitLOF = regexp.MustCompile(`^[0-9]{1,6}(?:/[0-9]{1,6})?$`)
	afBareLOF = regexp.MustCompile(`^[0-9]{5,6}(?:/[0-9]{1,6})?$`)
)

func afCleanName(value string) string {
	value = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(value), "."))
	value = afPrefix.ReplaceAllString(value, "")
	value = afHealth.ReplaceAllString(value, "")
	return strings.TrimSpace(value)
}

func afRef(value, sex string, bare bool) *Ref {
	name := afCleanName(value)
	var reg, listed string
	if m := afNumber.FindStringSubmatch(name); len(m) == 4 {
		name = strings.TrimSpace(m[1])
		number := strings.ReplaceAll(m[3], " ", "")
		// In the stud directory LOF is explicitly the search identifier; in
		// litter rows foreign numbers also occur. Keep plausible bare numbers
		// as source-local identifiers, never as assumed LOF registrations.
		if afBareLOF.MatchString(number) || m[2] != "" && afExplicitLOF.MatchString(number) {
			listed = number
			if bare || m[2] != "" {
				reg = number
			}
		}
	}
	if normalize(name) == "" || normalize(name) == "inconnu" || normalize(name) == "nonrenseigné" {
		return nil
	}
	r := Ref{Name: name, Sex: sex}
	if listed != "" {
		// The same published number and dog name give a source-local key
		// even when the underlying studbook is not explicitly specified.
		r.ID = fmt.Sprintf("listed:%s:%x", listed, sha256.Sum256([]byte(normalize(name))))
	}
	if reg != "" {
		r.Registry, r.Registration = "LOF", reg
	}
	if validRef(r) != nil {
		return nil
	}
	return &r
}

// Direct cells only: layout tables containing nested data tables must not
// repeat or accidentally pair the data from several different litters.
func afCells(row *html.Node) []string {
	var values []string
	for c := row.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && (c.Data == "td" || c.Data == "th") {
			if tag(c, "table") != nil {
				return nil
			}
			values = append(values, nodeText(c))
		}
	}
	return values
}

func afStudRecords(doc *html.Node, sourceURL string) ([]Record, error) {
	var records []Record
	for _, row := range nodes(doc, func(n *html.Node) bool { return n.Data == "tr" }) {
		for _, value := range afCells(row) {
			m := afStudLine.FindStringSubmatch(value)
			if len(m) != 3 {
				continue
			}
			ref := afRef(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m[1]), " LOF"))+" LOF "+m[2], "M", true)
			if ref != nil && ref.ID != "" {
				records = append(records, Record{Ref: *ref, URL: sourceURL})
			}
		}
	}
	if len(records) == 0 || len(records) > 10000 {
		return nil, errors.New("AFBoxer stud listing unrecognised or too large")
	}
	return records, nil
}

func afLabel(s string) string {
	return normalize(strings.NewReplacer("é", "e", "è", "e", "ê", "e", "É", "e", "È", "e").Replace(s))
}

// Each explicit stud/dam row is followed by the corresponding labelled
// parents. A new dog or litter header ends the previous block.
func afLitterRecords(doc *html.Node, sourceURL string) ([]Record, error) {
	var records []Record
	blocks := 0
	var current *Record
	seen := map[string]bool{}
	finish := func() {
		if current != nil && current.ID != "" && validateRecord(*current) == nil {
			records = append(records, *current)
		}
		current = nil
		seen = map[string]bool{}
	}
	for _, row := range nodes(doc, func(n *html.Node) bool { return n.Data == "tr" }) {
		cells := afCells(row)
		if len(cells) < 2 {
			continue
		}
		label := afLabel(cells[0])
		switch label {
		case "etalon", "lice":
			blocks++
			finish()
			sex := "M"
			if label == "lice" {
				sex = "F"
			}
			if ref := afRef(cells[1], sex, false); ref != nil {
				// Bare 5/6-digit numbers also appear on these public lists.
				// Treat them as candidate LOF only if explicitly labelled
				// elsewhere (stud records or an existing matching LOF).
				current = &Record{Ref: *ref, URL: sourceURL}
			}
		}
		if strings.HasPrefix(label, "portee") || strings.HasPrefix(label, "sailliesle") {
			finish()
			continue
		}
		var role, sex string
		switch label {
		case "peredeletalon":
			role, sex = "sire", "M"
		case "meredeletalon":
			role, sex = "dam", "M"
		case "peredelalice":
			role, sex = "sire", "F"
		case "meredelalice":
			role, sex = "dam", "F"
		}
		if role == "" || current == nil {
			continue
		}
		if current.Sex != sex || seen[role] {
			return nil, errors.New("AFBoxer litter parent rows do not match dog block")
		}
		seen[role] = true
		parentSex := "M"
		if role == "dam" {
			parentSex = "F"
		}
		ref := afRef(cells[1], parentSex, false)
		if role == "sire" {
			current.Sire = ref
		} else {
			current.Dam = ref
		}
	}
	finish()
	if blocks == 0 && strings.Contains(strings.ToLower(nodeText(doc)), "aucune annonce dans cette région") { return nil,nil }
	if blocks == 0 || len(records) > 10000 {
		return nil, errors.New("AFBoxer litter listing unrecognised or too large")
	}
	return records, nil
}

// Merge repeated appearances of the same source-local dog; refuse conflicting
// parent evidence rather than choosing an arbitrary litter.
func afMerge(a, b Record) (Record, error) {
	if a.ID != b.ID || normalize(a.Name) != normalize(b.Name) || a.Sex != b.Sex ||
		(a.Registration != "" && b.Registration != "" && registrationKey(a.Ref) != registrationKey(b.Ref)) {
		return Record{}, errors.New("AFBoxer conflicting dog identity")
	}
	if a.Registration == "" {
		a.Registry, a.Registration = b.Registry, b.Registration
	}
	for _, pair := range []struct {
		dst **Ref
		src *Ref
	}{{&a.Sire,b.Sire},{&a.Dam,b.Dam}} {
		if pair.src == nil { continue }
		old := *pair.dst
		if old != nil && (normalize(old.Name) != normalize(pair.src.Name) ||
			(old.ID != "" && pair.src.ID != "" && old.ID != pair.src.ID)) {
			return Record{}, errors.New("AFBoxer conflicting parent evidence")
		}
		if old == nil || old.ID == "" || old.Registration == "" && pair.src.Registration != "" {
			*pair.dst = pair.src
			a.URL = b.URL
		}
	}
	return a, nil
}

type afListingParseError struct { err error }
func (e *afListingParseError) Error() string { return e.err.Error() }
func (e *afListingParseError) Unwrap() error { return e.err }

func (s *PublicRegistry) afPage(ctx context.Context, path string, q url.Values, studs bool) ([]Record, error) {
	key := path
	if len(q) > 0 { key += "?"+q.Encode() }
	if page, ok := s.afCache[key]; ok && time.Now().Before(page.until) {
		logger(ctx).Debug("AFBoxer listing cache hit","records",len(page.records))
		return page.records,nil
	}
	doc,e := s.get(ctx,path,q)
	if e != nil { return nil,&manualPageError{location:afOrigin+key,err:e} }
	var records []Record
	if studs { records,e=afStudRecords(doc,afOrigin+key) } else { records,e=afLitterRecords(doc,afOrigin+key) }
	if e != nil { return nil,&manualPageError{location:afOrigin+key,err:&afListingParseError{err:e}} }
	if s.afCache == nil { s.afCache=map[string]afPage{} }
	s.afCache[key]=afPage{records:records,until:time.Now().Add(15*time.Minute)}
	return records,nil
}

// Match registration before names. Bare listing numbers aren't necessarily
// LOF; only promote a matching number when an equivalent LOF is already known
// for the same name, or a stud-directory entry supplied LOF evidence.
func afMatch(d Dog, r Record, ids map[string]map[string]bool) (Record, bool, bool) {
	if !compatible(d,r.Ref) { return r,false,false }
	if r.Registration == "" && normalize(d.Name)==normalize(r.Name) {
		for _, reg := range d.Registrations {
			number:=strings.ReplaceAll(strings.TrimSpace(reg.Registration)," ","")
			if normalize(reg.Registry)=="lof" && afExplicitLOF.MatchString(number) &&
				strings.HasPrefix(r.ID,"listed:"+number+":") {
				r.Registry,r.Registration="LOF",number
				break
			}
		}
	}
	if !poCompatible(d,r.Ref) { return r,false,false }
	if matches(d,r.Ref,afSource,ids) { return r,true,true }
	// Do not accept name-only candidates against a conflicting or missing
	// registration on an already identified dog.
	return r,false,sameName(d,r.Ref) && d.DOB=="" && len(d.Registrations)==0 && len(ids)==0
}

func afSelect(d Dog, ids map[string]map[string]bool, all []Record, children map[string][]Sourced, complete bool) ([]Sourced,error) {
	// A numbered parent explicitly named in a litter may itself be the
	// requested dog, even when it is absent from the current stud list.
	// Keep only numbered refs; names alone cannot serve as source anchors.
	records := append([]Record(nil), all...)
	for _, r := range all {
		for _, p := range []*Ref{r.Sire, r.Dam} {
			if p != nil && p.ID != "" {
				records = append(records, Record{Ref: *p, URL: r.URL})
			}
		}
	}
	byID:=map[string]Record{}
	bad:=map[string]bool{}
	for _,r:=range records {
		if old,ok:=byID[r.ID];ok {
			merged,e:=afMerge(old,r)
			if e!=nil { bad[r.ID]=true;continue }
			byID[r.ID]=merged
		}else{byID[r.ID]=r}
	}
	var strong,weak []Sourced
	for id,r:=range byID {
		rec,anchored,match:=afMatch(d,r,ids)
		if !match {continue}
		if bad[id] {return nil,errors.New("AFBoxer conflicting records for matching dog")}
		sourced:=Sourced{Source:afSource,Record:rec}
		if anchored {strong=append(strong,sourced)}else if complete {weak=append(weak,sourced)}
	}
	selected:=strong
	if len(selected)==0 {selected=weak}
	if len(selected)>1 {return nil,errors.New("AFBoxer ambiguous dog; provide LOF number")}
	if children!=nil && len(selected)==0 {
  for _,r:=range all {
   if bad[r.ID]||matches(d,r.Ref,afSource,ids){continue}
   for _,p:=range []*Ref{r.Sire,r.Dam}{
    if p==nil||!compatible(d,*p)||!sameName(d,*p)&&!matches(d,*p,afSource,ids){continue}
    // A numbered parent can be independently verified by the worker;
    // unnumbered names are review candidates, not automatic links.
    candidate:=r
    parent,_,_:=afMatch(d,Record{Ref:*p},ids)
    if p==r.Sire {candidate.Sire=&parent.Ref}else{candidate.Dam=&parent.Ref}
    if validateRecord(candidate)==nil{children[""]=append(children[""],Sourced{Source:afSource,Record:candidate})}
    break
   }
  }
 }
 if len(selected)==0 || children==nil {return selected,nil}
	parent:=selected[0].Record
	for id,r:=range byID {
		if id==parent.ID || bad[id] {continue}
		for _,p:=range []*Ref{r.Sire,r.Dam} {
			if p==nil || p.Sex!=parent.Sex {continue}
			// Name-only parentage cannot establish an offspring identity.
			if p.ID!="" && p.ID==parent.ID || refsAgree(*p,parent.Ref) {
				if validateRecord(r)!=nil {continue}
				children[parent.ID]=append(children[parent.ID],Sourced{Source:afSource,Record:r})
				break
			}
		}
	}
	return selected,nil
}

// Only published national and regional listing addresses are allowed.
var afExtraPath=regexp.MustCompile(`^/Chiots/affiche_(portee|saillie)_(NO|NE|SO|SE|IF)\.php$`)
func afExtraConfig(value string)([]string,error){
 var out []string
 seen:=map[string]bool{}
 for _,raw:=range strings.Split(value,","){
  if strings.TrimSpace(raw)==""{continue}
  u,e:=url.Parse(strings.TrimSpace(raw))
  if e!=nil||u.Scheme!="https"||u.Host!="www.afboxer.com"||u.User!=nil||u.Fragment!=""||u.RawQuery!=""||!afExtraPath.MatchString(u.Path){return nil,errors.New("invalid AFBoxer regional litter catalogue URL")}
  if !seen[u.String()]{out=append(out,u.String());seen[u.String()]=true}
 }
 if len(out)>5{return nil,errors.New("select at most five AFBoxer regional listing URLs")}
 return out,nil
}

func (s *PublicRegistry) afLookup(ctx context.Context,d Dog,ids map[string]map[string]bool,children map[string][]Sourced) ([]Sourced,error) {
	var all []Record
	var warnings error
	pages:= []struct{path string;q url.Values;studs bool}{
		{afStuds,nil,true},
		{afLitters,url.Values{"type":{"portee"}},false},
		{afLitters,url.Values{"type":{"saillie"}},false},
	}
	for _,raw:=range s.afExtraURLs {
		u,e:=url.Parse(raw);if e!=nil{return nil,e}
		pages=append(pages,struct{path string;q url.Values;studs bool}{u.Path,u.Query(),false})
	}
	for _,page:=range pages{
		records,e:=s.afPage(ctx,page.path,page.q,page.studs)
		if e!=nil {
			warnings=errors.Join(warnings,e)
			// An unfamiliar listing layout is not a network cooldown.
			// Other explicitly supported public listings may still work.
			var parseErr *afListingParseError
			if errors.As(e,&parseErr) {continue}
			// No more network requests during a shared cooldown or denial.
			break
		}
		all=append(all,records...)
	}
	selected,e:=afSelect(d,ids,all,children,warnings==nil)
	return selected,errors.Join(warnings,e)
}
