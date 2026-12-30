package main

// Chiens de France publishes individual dogs on the central directory as
// well as on breeder subdomains. Only the fixed central origin is queried.
import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

const cdfSource = "chiens-de-france"
const cdfOrigin = "https://www.chiens-de-france.com"
const cdfDetails = "/chien/"
const cdfDirectory = "/chiens"

var cdfBreederHost = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.chiens-de-france\.com$`)
var cdfLOF = regexp.MustCompile(`(?i)^(?:LOF\s*(?:2\s*BOX\.?\s*)?)?([0-9]+(?:\s*/\s*[0-9]+)?)$`)
var cdfBirth = regexp.MustCompile(`(?i)^né(?:e)? le ([0-9]{2}/[0-9]{2}/[0-9]{4})$`)

// Breeder profile URLs are accepted as input but mapped to the same numeric
// central profile ID. The supplied host is never contacted.
func cdfProfileID(raw string, relative bool) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return ""
	}
	path := u.Path
	if u.Scheme == "" && u.Host == "" {
		if !relative {
			return ""
		}
	} else if u.Scheme == "https" {
		host := strings.ToLower(u.Host)
		if host != "www.chiens-de-france.com" && host != "chiens-de-france.com" {
			if !cdfBreederHost.MatchString(host) || !strings.HasPrefix(path, "/boxer/chien/") {
				return ""
			}
			path = strings.TrimPrefix(path, "/boxer")
		}
	} else {
		return ""
	}
	if !strings.HasPrefix(path, cdfDetails) {
		return ""
	}
	id := strings.TrimPrefix(path, cdfDetails)
	if !numericID.MatchString(id) {
		return ""
	}
	return id
}

func cdfSeed(ctx context.Context, q querier, dogID int64) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, "SELECT source_id FROM registry_seeds WHERE dog_id=$1 AND source=$2", dogID, cdfSource).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func cdfSex(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "mâle", "male":
		return "M"
	case "femelle":
		return "F"
	default:
		return ""
	}
}

func cdfName(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(strings.ToLower(s), "ch. ") {
		s = strings.TrimSpace(s[4:])
	}
	return s
}

func cdfRegistration(ref *Ref, s string) {
	if m := cdfLOF.FindStringSubmatch(strings.TrimSpace(s)); len(m) == 2 {
		ref.Registry = "LOF"
		ref.Registration = strings.ReplaceAll(m[1], " ", "")
	}
}

type cdfToken struct {
	text string
	link string
	heading bool
}

// Preserve the document's order and explicit labels. An anchor is a single
// token; image alt text is used only for a dog-profile anchor with no text.
func cdfTokens(doc *html.Node) []cdfToken {
	var out []cdfToken
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil { return }
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "nav", "footer", "template":
				return
			case "h1", "h2", "h3", "h4", "h5", "h6":
				out = append(out, cdfToken{text: nodeText(n), heading: true, link: cdfProfileID(attr(tag(n,"a"),"href"),true)})
				return
			case "a":
				value := nodeText(n)
				id := cdfProfileID(attr(n, "href"), true)
				if id != "" {
					if value == "" { value = attr(tag(n,"img"),"alt") }
					out = append(out,cdfToken{text:strings.TrimSpace(value),link:id})
					return
				}
			}
		}
		if n.Type == html.TextNode {
			if value := strings.Join(strings.Fields(n.Data), " "); value != "" {
				out = append(out,cdfToken{text:value})
			}
		}
		for child:=n.FirstChild;child!=nil;child=child.NextSibling {walk(child)}
	}
	walk(doc)
	return out
}

func cdfLabel(s string) string {
	return strings.ToLower(strings.TrimSpace(strings.TrimSuffix(s,":")))
}

func cdfProfile(doc *html.Node, id string) (Record,error) {
	const prefix = "Chien Boxer "
	name := ""
	for _, h := range nodes(doc,func(n *html.Node)bool{return n.Data=="h1"}){
		value:=nodeText(h)
		if strings.HasPrefix(strings.ToLower(value),strings.ToLower(prefix)){
			if name!="" && name!=value{return Record{},errors.New("Chiens de France conflicting headings")}
			name=value
		}
	}
	if name=="" || !numericID.MatchString(id) {
		return Record{},errors.New("Chiens de France Boxer profile not recognised")
	}
	r := Record{Ref:Ref{ID:id,Name:cdfName(name[len(prefix):])},URL:cdfOrigin+cdfDetails+id}
	tokens:=cdfTokens(doc)
	// Only read identity fields between the Boxer title and the end of the
	// information section, not unrelated dogs, breeder details or show results.
	sawTitle,inProfile, information, parents := false,false,false,false
	role := ""
	var sireSeen,damSeen,lofConfirmed bool
	var originNumber string
	for i,t:=range tokens {
		label:=cdfLabel(t.text)
		if t.heading {
			switch {
			case strings.EqualFold(t.text,name): sawTitle=true;inProfile=true
			case inProfile && label=="informations sur le chien":information=true
			case sawTitle && label=="les parents":information=false;inProfile=false;parents=true;role=""
			case parents: parents=false;inProfile=false
			case information: information=false;inProfile=false
			}
		}
		if inProfile && !parents {
			// Sex may be in the first profile overview or the information list.
			if label=="sexe" && i+1<len(tokens) {
				if sex:=cdfSex(tokens[i+1].text);sex!="" {
					if r.Sex!="" && r.Sex!=sex{return r,errors.New("Chiens de France conflicting sex")}
					r.Sex=sex
				}
			}
			if m:=cdfBirth.FindStringSubmatch(t.text);len(m)==2{
				if dob:=registryDate(strings.ReplaceAll(m[1],"/","-"));dob!=""{
					if r.DOB!=""&&r.DOB!=dob{return r,errors.New("Chiens de France conflicting birth dates")}
					r.DOB=dob
				}
			}
			if (label=="inscrit au livre d'origine" || label=="inscrit au lof ?") && i+1<len(tokens) && strings.EqualFold(tokens[i+1].text,"LOF") {
				lofConfirmed=true
			}
			if information && i+1<len(tokens) {
				next:=tokens[i+1].text
				switch label {
				case "n° d'origine","n° origine":
					if originNumber!="" && originNumber!=next{return r,errors.New("Chiens de France conflicting origin numbers")}
					originNumber=next
				case "couleur":
					if len(next)<=150 {r.Colour=next}
				}
			}
		}
		if !parents {continue}
		// The page explicitly lists direct parents followed by grandparents.
		// A grandparent's link must never become the sire or dam.
		switch label {
		case "père":role="sire";sireSeen=true;continue
		case "mère":role="dam";damSeen=true;continue
		case "grand père","grand-père","grand mère","grand-mère":role="";continue
		}
		// Some versions put the role and name in the same profile anchor.
		value:=t.text
		for _,p:=range []struct{prefix,role string}{{"Père ","sire"},{"Mère ","dam"}} {
			if t.link!="" && strings.HasPrefix(value,p.prefix) {
				role=p.role;value=strings.TrimSpace(strings.TrimPrefix(value,p.prefix))
				if role=="sire"{sireSeen=true}else{damSeen=true}
			}
		}
		if role=="" {continue}
		if value=="" && i+1<len(tokens) && !tokens[i+1].heading && tokens[i+1].link=="" {
			value=tokens[i+1].text
		}
		if value=="" || strings.EqualFold(value,"inconnu") || strings.EqualFold(value,"non renseigné"){role="";continue}
		if strings.HasPrefix(strings.ToLower(value),"pédigree") {role="";continue}
		p:=Ref{ID:t.link,Name:cdfName(value),Sex:"M"}
		dest:=&r.Sire
		if role=="dam"{p.Sex="F";dest=&r.Dam}
		if p.ID==id || p.Name=="" || cdfLabel(p.Name)=="grand père" || cdfLabel(p.Name)=="grand mère" || validRef(p)!=nil {
			return r,errors.New("Chiens de France invalid parent link")
		}
		if *dest!=nil{
			if normalize((*dest).Name)!=normalize(p.Name)||((*dest).ID!=""&&p.ID!=""&&(*dest).ID!=p.ID){return r,errors.New("Chiens de France conflicting parent identity")}
			if (*dest).ID!=""{p.ID=(*dest).ID}
		}
		*dest=&p
		role=""
	}
	if lofConfirmed || strings.HasPrefix(strings.ToUpper(originNumber),"LOF") {
		cdfRegistration(&r.Ref,originNumber)
	}
	if r.Sex=="" || r.Name=="" || !sireSeen || !damSeen {
		return r,errors.New("Chiens de France profile or parent roles not recognised")
	}
	if r.Sire!=nil && r.Dam!=nil && r.Sire.ID==r.Dam.ID{return r,errors.New("Chiens de France identical sire and dam")}
	return r,validateRecord(r)
}

func cdfIdentity(d Dog,r Ref) bool {
	if !compatible(d,r){return false}
	for _,reg:=range d.Registrations{
		if normalize(reg.Registry)==normalize(r.Registry)&&reg.NumberDifferent(r){return false}
	}
	return identityMatch(d,r) || normalize(cdfName(d.Name))==normalize(cdfName(r.Name))
}

func (s *PublicRegistry) cdfLookup(ctx context.Context,d Dog,ids map[string]map[string]bool,children map[string][]Sourced)([]Sourced,error){
	candidates:=map[string]bool{}
	for id:=range ids[cdfSource]{if numericID.MatchString(id){candidates[id]=true}}
	seed:=""
	if s.Gate.DB!=nil{
		var e error
		seed,e=cdfSeed(ctx,s.Gate.DB,d.ID)
		if e!=nil{return nil,e}
		if numericID.MatchString(seed){candidates[seed]=true}
	}
	if len(candidates)==0{
		var e error
		candidates,e=s.cdfSearch(ctx,d)
		if e!=nil{return nil,e}
	}
	if len(candidates)>2{return nil,errors.New("Chiens de France ambiguous dog; provide profile URL")}
	var found []Sourced
	for id:=range candidates{
		doc,e:=s.get(ctx,cdfDetails+id,nil)
		if e!=nil{return nil,e}
		if doc==nil{return nil,errors.New("Chiens de France dog profile not found")}
		r,e:=cdfProfile(doc,id)
		if e!=nil{return nil,e}
		if !compatible(d,r.Ref){return nil,errors.New("Chiens de France profile conflicts with selected dog")}
		if !ids[cdfSource][id] && !cdfIdentity(d,r.Ref){continue}
		if seed==id && !ids[cdfSource][id] && ids!=nil{
			if ids[cdfSource]==nil{ids[cdfSource]=map[string]bool{}}
			ids[cdfSource][id]=true
		}
		found=append(found,Sourced{Source:cdfSource,Record:r})
	}
	if len(found)>1 && !refsAgree(found[0].Record.Ref,found[1].Record.Ref){
		return nil,errors.New("Chiens de France ambiguous dog; provide profile URL")
	}
	if children!=nil && len(found)>0{
		// "Les autres chiens Boxer" are recommendations, NOT offspring.
		return found,errors.New("Chiens de France has no verified offspring listing; offspring not retrieved")
	}
	return found,nil
}
