package main

// Public German club listings expose selected dogs, not an entire studbook.
// Keep a short-lived in-memory cache of parsed dog facts; never import a
// complete listing or invent the identity of unnamed puppies.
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

const (
	ibcSource = "ibc"
	ibcOrigin = "https://ibc-boxerclub.de"
	ibcStuds = "/deckruedenkatalog-deutscher-boxer.html"
	ibcLitters = "/welpenofferte-ibc.html"
	ibcMatings = "/deckanzeigen-ibc.html"
	munichSource = "boxer-klub-muenchen"
	munichOrigin = "https://www.bk-muenchen.de"
	munichOffers = "/offerten/"
	northernSource = "northern-boxer-club"
	northernOrigin = "https://thenorthernboxerclub.co.uk"
	northernPath = "/cc-records/index.html"
	councilSource = "uk-boxer-breed-council"
	councilOrigin = "https://www.boxerbreedcouncil.co.uk"
	councilPath = "/heartlist.html"
)

var (
	ibcProfilePath = regexp.MustCompile(`^/[a-z0-9][a-z0-9-]{0,150}\.html$`)
	munichOfferPath = regexp.MustCompile(`^/offerte/[a-z0-9][a-z0-9-]{0,180}/$`)
	germanNumber = regexp.MustCompile(`(?i)^(?:VDH\s*/\s*)?(?:DBZB|DZB)\s*([0-9]{1,12})$`)
	germanVDH = regexp.MustCompile(`(?i)^VDH\s+([0-9][A-Z0-9./-]{1,50})$`)
	clubTitle = regexp.MustCompile(`(?i)^CH\.?\s+`)
	clubSuffix = regexp.MustCompile(`(?i)\s+\((IBC|BK|KSS|NL|NBC)\)$`)
)

func regionalName(s string) string {
	return strings.TrimSpace(clubTitle.ReplaceAllString(clubSuffix.ReplaceAllString(strings.TrimSpace(s), ""), ""))
}

func regionalRef(name, sex string) *Ref {
	name = regionalName(name)
	switch normalize(name) {
	case "", "unknown", "unbekannt", "nichtbekannt", "notknown": return nil
	}
	r := Ref{Name:name,Sex:sex}
	if validRef(r)!=nil{return nil}
	return &r
}

func regionalDate(s string) string {
	s = strings.TrimSpace(s)
	if d:=registryDate(s);d!=""{return d}
	months:=[]struct{de,en string}{{"Januar","January"},{"Februar","February"},{"März","March"},{"April","April"},{"Mai","May"},{"Juni","June"},{"Juli","July"},{"August","August"},{"September","September"},{"Oktober","October"},{"November","November"},{"Dezember","December"}}
	for _,m:=range months{s=strings.ReplaceAll(s,m.de,m.en)}
	s=strings.ReplaceAll(s,"Sept ","Sep ")
	for _,layout:=range []string{"2 Jan 2006","2 January 2006","2. January 2006","02. January 2006"} {
		if t,e:=time.Parse(layout,s);e==nil{return t.Format("2006-01-02")}
	}
	return ""
}

func regionalRegistration(r *Ref, value string) {
	value=strings.TrimSpace(value)
	if m:=germanNumber.FindStringSubmatch(value);len(m)==2{r.Registry,r.Registration="DZB",m[1];return}
	if m:=germanVDH.FindStringSubmatch(value);len(m)==2{r.Registry,r.Registration="VDH",m[1];return}
	// Bare catalogue numbers do not identify their underlying registry.
	registration(r,value)
}

// Only exact, same-origin, observed links can be followed or stored as a
// profile. No redirects, arbitrary URL fetching or cross-origin navigation.
func regionalPath(raw,origin string,allowed *regexp.Regexp) string {
	base,_:=url.Parse(origin+"/")
	u,e:=url.Parse(raw)
	if e!=nil{return ""}
	u=base.ResolveReference(u)
	if u.Scheme!="https"||u.Host!=base.Host||u.User!=nil||u.RawQuery!=""||u.Fragment!=""||!allowed.MatchString(u.Path)||u.RawPath!=""{return ""}
	return u.Path
}

func regionalLines(n *html.Node) []string {
	var b strings.Builder
	var walk func(*html.Node)
	walk=func(x *html.Node){
		if x==nil{return}
		if x.Type==html.ElementNode {
			switch x.Data {case "script","style","template","noscript":return;case "br":b.WriteByte('\n');return}
		}
		if x.Type==html.TextNode{b.WriteString(x.Data)}
		for c:=x.FirstChild;c!=nil;c=c.NextSibling{walk(c)}
		if x.Type==html.ElementNode&&(x.Data=="p"||x.Data=="div"||x.Data=="li"){b.WriteByte('\n')}
	}
	walk(n)
	var lines []string
	for line:=range strings.SplitSeq(b.String(),"\n"){
		if line=strings.Join(strings.Fields(line)," ");line!=""{lines=append(lines,line)}
	}
	return lines
}

func regionalFields(n *html.Node) (map[string]string,error) {
	out:=map[string]string{}
	for _,line:=range regionalLines(n){
		key,val,ok:=strings.Cut(line,":")
		if !ok{continue}
		key=normalize(key)
		switch key{case "zbnr","zuchtbuchnummer","v","m","wt","name","vater","mutter","wurfdatum","registrierungsnummer":
			val=strings.TrimSpace(val)
			if old,exists:=out[key];exists&&old!=val{return nil,errors.New("conflicting regional listing fields")}
			out[key]=val
		}
	}
	return out,nil
}

// IBC's actual catalogue uses h2 + figure profile link + p fields with
// explicit V/M (father/mother), ZB-Nr and WT labels inside each card.
func ibcStudRecords(doc *html.Node) ([]Record,error) {
	if nodeText(first(doc,func(n *html.Node)bool{return n.Data=="h1"&&normalize(nodeText(n))=="ibcdeckrüdenkatalog"}))==""{return nil,errors.New("IBC stud catalogue not recognised")}
	var out []Record
	seen:=map[string]bool{}
	for _,card:=range nodes(doc,func(n *html.Node)bool{return n.Data=="div"&&hasClass(n,"ce_text")&&tag(n,"h2")!=nil&&tag(n,"figure")!=nil}){
		h:=tag(card,"h2")
		fields,e:=regionalFields(tag(card,"p"));if e!=nil{return nil,e}
		if _,ok:=fields["zbnr"];!ok{continue}
		path:=regionalPath(attr(tag(tag(card,"figure"),"a"),"href"),ibcOrigin,ibcProfilePath)
		ref:=regionalRef(nodeText(h),"M")
		if ref==nil||path==""||seen[path]{return nil,errors.New("IBC ambiguous stud card")}
		seen[path]=true
		ref.ID=path
		ref.DOB=regionalDate(fields["wt"])
		regionalRegistration(ref,fields["zbnr"])
		r:=Record{Ref:*ref,Sire:regionalRef(fields["v"],"M"),Dam:regionalRef(fields["m"],"F"),URL:ibcOrigin+path}
		if e=validateRecord(r);e!=nil{return nil,e}
		out=append(out,r)
	}
	if len(out)==0||len(out)>500{return nil,errors.New("IBC stud catalogue empty or unrecognised")}
	return out,nil
}

// A source-local observation key identifies a dog mentioned in a specific
// listing. It is not a registry number and is never used across providers.
func regionalObservationID(path, role, name string) string {
	return fmt.Sprintf("listing:%x",sha256.Sum256([]byte(path+"\x00"+role+"\x00"+normalize(name))))
}

func ibcFamilyRecords(doc *html.Node,path string) ([]Record,error) {
	heading:="welpenoffertenimibcev"
	if path==ibcMatings{heading="deckanzeigenimibcev"}
	if first(doc,func(n *html.Node)bool{return n.Data=="h1"&&normalize(nodeText(n))==heading})==nil{return nil,errors.New("IBC breeding listing not recognised")}
	var out []Record
	for _,p:=range nodes(doc,func(n *html.Node)bool{return n.Data=="p"}){
		fields,e:=regionalFields(p);if e!=nil{return nil,e}
		if fields["v"]==""||fields["m"]==""{continue}
		for _,x:=range []struct{name,sex,role string}{{fields["v"],"M","sire"},{fields["m"],"F","dam"}}{
			ref:=regionalRef(x.name,x.sex);if ref==nil{continue}
			ref.ID=regionalObservationID(path,x.role,ref.Name)
			out=append(out,Record{Ref:*ref,URL:ibcOrigin+path})
		}
	}
	if len(out)>500{return nil,errors.New("IBC breeding listing too large")}
	// A recognised page may have no current announcements.
	return out,nil
}

func munichOfferLinks(doc *html.Node) ([]string,error) {
	if first(doc,func(n *html.Node)bool{return n.Data=="h1"&&normalize(nodeText(n))=="aktuelleoffertenvonwelpenundjunghunden"})==nil{return nil,errors.New("Munich offers directory not recognised")}
	var out []string
	seen:=map[string]bool{}
	for _,a:=range nodes(doc,func(n *html.Node)bool{return n.Data=="a"&&normalize(nodeText(n))=="zudendetails"}){
		p:=regionalPath(attr(a,"href"),munichOrigin,munichOfferPath)
		if p!=""&&!seen[p]{seen[p]=true;out=append(out,p)}
	}
	if len(out)>8{return nil,errors.New("Munich offer directory exceeds bounded lookup limit; try authorised import")}
	return out,nil
}

// Read only fields under the labelled father/mother sections. A litter
// announcement is not an individual puppy record or a complete pedigree.
func regexpHeading(tag string)bool{return len(tag)==2&&tag[0]=='h'&&tag[1]>='1'&&tag[1]<='6'}

func munichOfferRecords(doc *html.Node,path string) ([]Record,error) {
	if doc==nil||!munichOfferPath.MatchString(path){return nil,errors.New("Munich offer missing")}
	var out []Record
	for _,h:=range nodes(doc,func(n *html.Node)bool{return n.Data=="h3"}){
		role,sex:="",""
		switch normalize(nodeText(h)){case "informationenzumvater":role,sex="sire","M";case "informationenzurmutter":role,sex="dam","F"}
		if role==""{continue}
		// Headings and details can be separate Elementor widgets. Traverse
		// in document order from this heading until the next section heading,
		// reading only explicitly labelled name/registration fields.
		var block *html.Node
		active,done:=false,false
		var visit func(*html.Node)
		visit=func(n *html.Node){
			if n==nil||done{return}
			if n==h{active=true;return}
			if active&&n.Type==html.ElementNode&&regexpHeading(n.Data){done=true;return}
			if active&&n.Type==html.ElementNode&&(n.Data=="p"||n.Data=="div"||n.Data=="li")&&len(nodes(n,func(x *html.Node)bool{return regexpHeading(x.Data)}))==0{
				if fields,e:=regionalFields(n);e==nil&&fields["name"]!=""{block=n;done=true;return}
			}
			for c:=n.FirstChild;c!=nil;c=c.NextSibling{visit(c)}
		}
		visit(doc)
		if block==nil{return nil,errors.New("Munich parent section not recognised")}
		fields,e:=regionalFields(block);if e!=nil{return nil,e}
		ref:=regionalRef(fields["name"],sex)
		if ref==nil{continue}
		ref.ID=regionalObservationID(path,role,ref.Name)
		regionalRegistration(ref,fields["zbnr"])
		out=append(out,Record{Ref:*ref,URL:munichOrigin+path})
	}
	if len(out)!=2{return nil,errors.New("Munich offer parent pair not recognised")}
	return out,nil
}

// Return exactly one compatible identity; prefer provider IDs, registrations
// and exact name+date over a unique name-only seed. Do not equate unrelated
// source-local IDs or promote a listing name to a confirmed child.
func regionalSelect(source string,d Dog,ids map[string]map[string]bool,records []Record,complete bool) ([]Sourced,error) {
	var strong,weak []Sourced
	seen:=map[string]bool{}
	for _,r:=range records{
		if !poCompatible(d,r.Ref)||seen[r.ID]{continue}
		seen[r.ID]=true
		if matches(d,r.Ref,source,ids){strong=append(strong,Sourced{Source:source,Record:r})
		}else if complete&&sameName(d,r.Ref)&&d.DOB==""&&len(d.Registrations)==0&&len(ids)==0{weak=append(weak,Sourced{Source:source,Record:r})}
	}
	if len(strong)>0{
		if len(strong)>1{return nil,errors.New("multiple regional records match identity")}
		return strong,nil
	}
	if len(weak)>1{return nil,errors.New("ambiguous regional name; provide registration or date of birth")}
	return weak,nil
}

func (s *PublicRegistry) regionalPage(ctx context.Context,path string,parse func(*html.Node)([]Record,error)) ([]Record,error) {
	if p,ok:=s.afCache[path];ok&&time.Now().Before(p.until){return p.records,nil}
	doc,e:=s.get(ctx,path,nil);if e!=nil{return nil,e}
	if doc==nil{return nil,errors.New("regional listing page missing")}
	records,e:=parse(doc);if e!=nil{return nil,e}
	if s.afCache==nil{s.afCache=map[string]afPage{}}
	// Bound cache size across changing offer URLs.
	if len(s.afCache)>=32{s.afCache=map[string]afPage{}}
	s.afCache[path]=afPage{records:records,until:time.Now().Add(30*time.Minute)}
	return records,nil
}

func (s *PublicRegistry) ibcLookup(ctx context.Context,d Dog,ids map[string]map[string]bool,children map[string][]Sourced)([]Sourced,error){
	studs,e:=s.regionalPage(ctx,ibcStuds,ibcStudRecords);if e!=nil{return nil,e}
	found,e:=regionalSelect(ibcSource,d,ids,studs,true)
	if e!=nil||len(found)>0{return found,e}
	// Announcements supplement the stud catalogue; they don't enumerate
	// individually named offspring. Group counts must never become dogs.
	var records []Record
	for _,path:=range []string{ibcLitters,ibcMatings}{
		r,e:=s.regionalPage(ctx,path,func(doc *html.Node)([]Record,error){return ibcFamilyRecords(doc,path)})
		if e!=nil{return nil,e}
		records=append(records,r...)
	}
	return regionalSelect(ibcSource,d,ids,records,true)
}

func (s *PublicRegistry) munichLookup(ctx context.Context,d Dog,ids map[string]map[string]bool,children map[string][]Sourced)([]Sourced,error){
	// Cache the parsed combined listing, not markup or personal details.
	if p,ok:=s.afCache[munichOffers];ok&&time.Now().Before(p.until){return regionalSelect(munichSource,d,ids,p.records,true)}
	doc,e:=s.get(ctx,munichOffers,nil);if e!=nil{return nil,e}
	if doc==nil{return nil,errors.New("Munich offers directory missing")}
	paths,e:=munichOfferLinks(doc);if e!=nil{return nil,e}
	var records []Record
	for _,path:=range paths{
		r,e:=s.regionalPage(ctx,path,func(doc *html.Node)([]Record,error){return munichOfferRecords(doc,path)})
		if e!=nil{return regionalSelectWithWarning(munichSource,d,ids,records,e)}
		records=append(records,r...)
	}
	if s.afCache==nil{s.afCache=map[string]afPage{}}
	s.afCache[munichOffers]=afPage{records:records,until:time.Now().Add(30*time.Minute)}
	return regionalSelect(munichSource,d,ids,records,true)
}

func regionalSelectWithWarning(source string,d Dog,ids map[string]map[string]bool,records []Record,warning error)([]Sourced,error){
	found,e:=regionalSelect(source,d,ids,records,false)
	return found,errors.Join(warning,e)
}
