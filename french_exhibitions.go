package main

// Exhibition catalogues are supplementary evidence, not national studbooks.
// Only explicitly configured public event pages are fetched. Cache dog facts
// in memory; the worker persists only relevant records and source locations.
import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const (
	cediaSource = "cedia"
	cediaOrigin = "https://www.cedia.fr"
	afExhibitionSource = "afboxer-exhibitions"
	sccExpoSource = "scc-expo"
	sccExpoOrigin = "https://www.sccexpo.fr"
	maxExhibitionPages = 8
)

type exhibitionPage struct {
	records []Record
	until time.Time
	warning error
}

// Reject arbitrary origins, credentials, fragments, paths and unexpected
// parameters. All URLs must designate actual public catalogue pages.
func exhibitionURL(source, raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("invalid exhibition catalogue URL")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil { return nil, errors.New("invalid exhibition catalogue query") }
	for _, values := range q {
		if len(values) != 1 || len(values[0]) > 200 { return nil, errors.New("invalid exhibition catalogue parameter") }
	}
	valid := false
	var allowed string
	switch source {
	case cediaSource:
		if u.Host == "cedia.fr" { u.Host = "www.cedia.fr" }
		valid = u.Host == "www.cedia.fr" && u.Path == "/default.asp" && q.Get("ChoixMenu") == "DetailRes" && numericID.MatchString(q.Get("CodeExpoRes")) && cediaBoxerRace(q.Get("ID_raceRes"))
		allowed = "Annee ChoixMenu CodeExpoRes FiltreDepart GroupeSel ID_clubRes ID_raceRes Lib_clubRes ListeTypeExpo TypeExpoRes"
	case afExhibitionSource:
		valid = u.Host == "www.afboxer.com" && u.Path == "/Catalogue/resultats.php" && numericID.MatchString(q.Get("supok"))
		allowed = "supok"
	case sccExpoSource:
		p := strings.ToLower(u.Path)
		valid = u.Host == "www.sccexpo.fr" && (p == "/fr-fr/home/ecatalog" || p == "/fr-fr/home/ecatalogsubject") && numericID.MatchString(q.Get("idMani")) && numericID.MatchString(q.Get("day"))
		if strings.HasSuffix(p, "subject") { valid = valid && numericID.MatchString(q.Get("catalogId")) }
		allowed = "catalogId day idMani lang origin search tab"
	}
	for key := range q {
		if !strings.Contains(" "+allowed+" ", " "+key+" ") { valid = false }
	}
	if !valid || len(u.String()) > 1000 { return nil, errors.New("unsupported public exhibition catalogue URL") }
	u.RawQuery = q.Encode()
	return u, nil
}

func exhibitionConfig(source, value string) ([]string, error) {
	var urls []string
	seen := map[string]bool{}
	for _, raw := range strings.Split(value, ",") {
		if strings.TrimSpace(raw) == "" { continue }
		u, err := exhibitionURL(source, raw)
		if err != nil { return nil, fmt.Errorf("%s: %w", source, err) }
		if !seen[u.String()] { urls = append(urls, u.String()); seen[u.String()] = true }
	}
	if len(urls) == 0 || len(urls) > maxExhibitionPages { return nil, fmt.Errorf("%s requires 1–%d selected catalogue URLs", source, maxExhibitionPages) }
	return urls, nil
}

var (
	expoSexPattern = regexp.MustCompile(`(?i)\b(MALE|MÂLE|MALES|MÂLES|FEMELLE|FEMELLES)\b`)
	expoNumber = regexp.MustCompile(`(?i)^\s*([0-9]+)\s*[-–]\s*(.+?)\s*\(ID:[^)]*?\b([A-Z]+):\s*([^)]*)\)\s*(.*?)\s+Né[e]? le\s+([0-9]{1,2}/[0-9]{1,2}/[0-9]{4})(?:\s|$)`)
	expoAFDOB = regexp.MustCompile(`(?i)^naiss\.\s*([0-9]{1,2}/[0-9]{1,2}/[0-9]{4})$`)
	expoParentNumber = regexp.MustCompile(`(?i)^(.+?)\s+\((LOF|LOI|LOE|LOSH|NHSB|DZB|DBZB|KC|ROI)[: ]+([0-9][0-9A-Za-z/ -]*)\)$`)
)

func expoSex(value string) string {
	m := expoSexPattern.FindStringSubmatch(value)
	if len(m) == 0 { return "" }
	if strings.HasPrefix(strings.ToLower(m[1]), "f") { return "F" }
	return "M"
}
func expoColour(value string) string {
	value = strings.ToLower(value)
	if strings.Contains(value,"fauve") { return "fawn" }
	if strings.Contains(value,"bring") { return "brindle" }
	if strings.Contains(value,"blanc") { return "white" }
	return ""
}
func expoDate(value string) string {
	for _, layout := range []string{"2/1/2006", "02/01/2006", "2006-01-02"} {
		if date, err := time.Parse(layout, strings.TrimSpace(value)); err == nil { return date.Format("2006-01-02") }
	}
	return sccDate(value)
}
func expoRegistration(ref *Ref, value string) {
	value = strings.TrimSpace(strings.ReplaceAll(value, ":", " "))
	// Some Italian catalogues explicitly print LOI ROI.
	if strings.HasPrefix(strings.ToUpper(value), "LOI ROI ") { value = strings.TrimSpace(value[4:]) }
	registration(ref, value)
}
func expoParent(value, sex string) *Ref {
	name := strings.TrimSpace(value)
	if name == "" || normalize(name) == "inconnu" || normalize(name) == "nonrenseigne" || strings.Contains(name,"{{") { return nil }
	ref := Ref{Name:name,Sex:sex}
	if m := expoParentNumber.FindStringSubmatch(name); len(m) == 4 {
		ref.Name = strings.TrimSpace(m[1])
		expoRegistration(&ref, m[2]+" "+m[3])
	}
	if validRef(ref) != nil { return nil }
	return &ref
}
func expoParents(r *Record, text, separator string) {
	parts := strings.Split(text, separator)
	if len(parts) != 2 { return }
	r.Sire, r.Dam = expoParent(parts[0],"M"), expoParent(parts[1],"F")
}
func expoID(r Record, location, number string) string {
	// Source-local observation key; do not make a catalogue number into a
	// registration or use a microchip as an identifier.
	// CEDIA catalogue numbers are scoped to one show and breed; SCC Expo
	// supplies an event/day/catalogue-record ID independent of search URL.
	if u,err:=url.Parse(location);err==nil {
		q:=u.Query()
		if u.Host=="www.cedia.fr" && numericID.MatchString(number) && q.Get("CodeExpoRes")!="" {
			return "show:"+q.Get("CodeExpoRes")+":"+q.Get("ID_raceRes")+":"+number
		}
		if u.Host=="www.sccexpo.fr" && numericID.MatchString(number) && q.Get("catalogId")!="" {
			return "show:"+q.Get("idMani")+":"+q.Get("day")+":"+q.Get("catalogId")
		}
	}
	return fmt.Sprintf("show:%x", sha256.Sum256([]byte(location+"\x00"+number+"\x00"+normalize(r.Name)+"\x00"+r.DOB+"\x00"+registrationKey(r.Ref))))
}

func cediaRecords(doc *html.Node, location string) ([]Record,error) {
	var records []Record
	sex, colour := "", ""
	boxer := false
	for _, row := range nodes(doc,func(n *html.Node)bool{return n.Data=="tr"}) {
		cells := afCells(row)
		for _, cell := range cells {
			if strings.Contains(strings.ToLower(cell),"boxer") && expoColour(cell)!="" && !strings.Contains(cell,"ID:") {
				boxer,colour = true,expoColour(cell)
			}
			// Only the explicitly selected Boxer breed pages are supported.
			if strings.Contains(strings.ToLower(cell),"juge") && expoSex(cell)!="" { sex=expoSex(cell) }
			m:=expoNumber.FindStringSubmatch(cell)
			if !boxer || sex=="" || len(m)!=7 { continue }
			r:=Record{Ref:Ref{Name:strings.TrimSpace(m[2]),Sex:sex,DOB:expoDate(m[6])},Colour:colour,URL:location}
			expoRegistration(&r.Ref,m[3]+" "+m[4])
			expoParents(&r,m[5]," X ")
			r.ID=expoID(r,location,m[1])
			if r.DOB!="" && validateRecord(r)==nil { records=append(records,r) }
		}
	}
	if len(records)==0 || len(records)>10000 { return nil,errors.New("CEDIA Boxer catalogue not recognised or too large") }
	return records,nil
}

func afExhibitionRecords(doc *html.Node, location string) ([]Record,error) {
	var records []Record
	var current *Record
	sex,colour := "", ""
	finish:=func(){
		if current!=nil && validateRecord(*current)==nil { records=append(records,*current) }
		current=nil
	}
	for _,row:=range nodes(doc,func(n *html.Node)bool{return n.Data=="tr"}) {
		cells:=afCells(row)
		if len(cells)==0 {continue}
		if strings.HasPrefix(strings.ToLower(cells[0]),"classe ") {
			finish();sex,colour=expoSex(cells[0]),expoColour(cells[0]);continue
		}
		if len(cells)>=5 && strings.HasPrefix(strings.ToLower(cells[3]),"identif.") {
			finish()
			m:=expoAFDOB.FindStringSubmatch(cells[4])
			if sex=="" || colour=="" || len(m)!=2 {continue}
			r:=Record{Ref:Ref{Name:cells[1],Sex:sex,DOB:expoDate(m[1])},Colour:colour,URL:location}
			expoRegistration(&r.Ref,cells[2])
			r.ID=expoID(r,location,"")
			if r.DOB!="" {current=&r}
			continue
		}
		if current!=nil && len(cells)>=1 {
			// The rank may span rows. The parent cell is the first
			// nonempty cell, or follows an empty rank cell. Never inspect
			// subsequent owner cells.
			parentCell:=cells[0]
			if parentCell=="" && len(cells)>=2 {parentCell=cells[1]}
			if strings.Count(parentCell," / ")==1 && !strings.HasPrefix(parentCell,"à ") {
				expoParents(current,parentCell," / ");finish()
			}
		}
	}
	finish()
	if len(records)==0 || len(records)>10000 { return nil,errors.New("AFBoxer exhibition catalogue not recognised or too large") }
	return records,nil
}

// Select independently sourced appearances; the existing identity matcher
// and conflict review combine agreeing records and preserve all source URLs.
// Name-only parent mentions are surfaced for review, never attached as
// verified children. Explicit parent numbers are eligible for automatic links.
func exhibitionSelect(source string,d Dog,ids map[string]map[string]bool,all []Record,children map[string][]Sourced,complete bool)([]Sourced,error){
	var candidates []Sourced
	for _,r:=range all {
		if matches(d,r.Ref,source,ids) || sameName(d,r.Ref) {
			candidates=append(candidates,Sourced{Source:source,Record:r})
		}
		// Explicitly identified parents can be indexed even if the parent
		// was not entered in the exhibition in its own right.
		for _,p:=range []*Ref{r.Sire,r.Dam} {
			if p==nil || registrationKey(*p)=="" || !matches(d,*p,source,ids) && !sameName(d,*p) {continue}
			parent:=Record{Ref:*p,URL:r.URL}
			parent.ID=expoID(parent,r.URL,"parent")
			candidates=append(candidates,Sourced{Source:source,Record:parent})
		}
	}
	selected,ambiguous:=exactCandidates(d,candidates,ids)
	if ambiguous { selected=candidates }
	if !complete && len(d.Registrations)==0 && d.DOB=="" && len(ids)==0 { selected=nil }
	if children!=nil {
		// The requested parent need not have competed in the event.
		// Pass direct parent mentions independently of profile selection;
		// the worker re-verifies against the persisted dog after all
		// sources have contributed identity evidence.
		for _,r:=range all {
			if matches(d,r.Ref,source,ids) {continue}
			for _,p:=range []*Ref{r.Sire,r.Dam} {
				if p==nil || !compatible(d,*p) {continue}
				if !matches(d,*p,source,ids) && !sameName(d,*p) {continue}
				if r.DOB!="" && d.DOB!="" && r.DOB<=d.DOB {continue}
				children[""]=append(children[""],Sourced{Source:source,Record:r})
				break
			}
		}
	}
	if ambiguous {return selected,errors.New("exhibition identity requires review")}
	return selected,nil
}

func (s *PublicRegistry) exhibitionLookup(ctx context.Context,d Dog,ids map[string]map[string]bool,children map[string][]Sourced)([]Sourced,error){
	var all []Record
	var warning error
	if s.exhibitionCache==nil {s.exhibitionCache=map[string]exhibitionPage{}}
	urls:=append([]string(nil),s.exhibitionURLs...)
	archiveLinks,archiveErr:=s.archiveCatalogues(ctx)
	warning=errors.Join(warning,archiveErr)
	seen:=map[string]bool{}
	for _,raw:=range urls{seen[raw]=true}
	for _,raw:=range archiveLinks{if !seen[raw]{urls=append(urls,raw);seen[raw]=true}}
	newArchivePages:=0
	incomplete:=false
	for i,raw:=range urls {
		u,e:=exhibitionURL(s.Info.ID,raw)
		if e!=nil {return nil,e}
		key:=u.String()
		if s.Info.ID==sccExpoSource && !strings.HasSuffix(strings.ToLower(u.Path),"subject") {
			key+="\x00"+normalize(d.Name)
			for _,reg:=range d.Registrations {key+="\x00"+registrationKey(reg)}
		}
		if cached,ok:=s.exhibitionCache[key];ok && time.Now().Before(cached.until) {
			all=append(all,cached.records...);warning=errors.Join(warning,cached.warning);continue
		}
		archived:=i>=len(s.exhibitionURLs)
		// Keep scanning cached facts even when the network budget is used up.
		if archiveErr!=nil || archived && newArchivePages>=archiveFetchLimit {
			incomplete=true;continue
		}
		if archived {newArchivePages++}
		var records []Record
		var parseErr error
		if s.Info.ID==sccExpoSource {
			records,e=s.sccExpoRecords(ctx,u,d)
		}else{
			var doc *html.Node
			doc,e=s.get(ctx,u.Path,u.Query())
			if e==nil && doc==nil {parseErr=errors.New("exhibition catalogue missing")}
			if e==nil && doc!=nil {
				if s.Info.ID==cediaSource {records,parseErr=cediaRecords(doc,u.String())}else{records,parseErr=afExhibitionRecords(doc,u.String())}
			}
		}
		all=append(all,records...)
		if e!=nil {warning=errors.Join(warning,&manualPageError{location:u.String(),err:e});archiveErr=e;continue}
		// A changed layout must not starve older catalogues; retain the
		// diagnostic and retry after expiry, not on every dog lookup.
		if parseErr!=nil{parseErr=&manualPageError{location:u.String(),err:parseErr}}
		warning=errors.Join(warning,parseErr)
		ttl:=15*time.Minute
		if archived {ttl=7*24*time.Hour}
		if parseErr!=nil {ttl=24*time.Hour}
		if len(s.exhibitionCache)>=archivePageLimit+maxExhibitionPages {
			for k,v:=range s.exhibitionCache {if time.Now().After(v.until){delete(s.exhibitionCache,k)}}
			if len(s.exhibitionCache)>=archivePageLimit+maxExhibitionPages {for k:=range s.exhibitionCache{delete(s.exhibitionCache,k);break}}
		}
		s.exhibitionCache[key]=exhibitionPage{records:records,until:time.Now().Add(ttl),warning:parseErr}
	}
	if incomplete {warning=errors.Join(warning,errors.New("exhibition archive search incomplete; remaining pages on later lookups"))}
	selected,e:=exhibitionSelect(s.Info.ID,d,ids,all,children,warning==nil)
	return selected,errors.Join(warning,e)
}

// A CEDIA export may be mapped from French column names without retaining
// owner/contact/chip details. The normal application CSV format also works.
func parseCediaCSV(data string)([]Record,error){
	for _,delimiter:=range []rune{';',','} {
		c:=csv.NewReader(strings.NewReader(strings.TrimPrefix(data,"\ufeff")));c.Comma=delimiter
		header,e:=c.Read();if e!=nil {continue}
		index:=map[string]int{}
		for i,h:=range header {index[afLabel(h)]=i}
		if _,ok:=index["id"];ok {if _,ok:=index["name"];ok && delimiter==',' {return parseCSV(strings.NewReader(data))}}
		if _,ok:=index["race"];!ok {continue}
		if _,ok:=index["nomduchien"];!ok {continue}
		var records []Record
		for rowNo:=2;;rowNo++ {
			row,e:=c.Read();if e==io.EOF {break};if e!=nil{return nil,e}
			get:=func(keys ...string)string{for _,k:=range keys{if i,ok:=index[k];ok{return strings.TrimSpace(row[i])}};return ""}
			race:=get("race")
			if !strings.Contains(strings.ToLower(race),"boxer") {continue}
			r:=Record{Ref:Ref{Name:get("nomduchien"),DOB:expoDate(get("datedenaissance","naissance")),Sex:sccSex(get("sexe"))},Colour:expoColour(race)}
			if lof:=get("lof");lof!="" {expoRegistration(&r.Ref,"LOF "+lof)}else{expoRegistration(&r.Ref,get("numerodenregistrement","livredesorigines"))}
			r.Sire,r.Dam=expoParent(get("pere"),"M"),expoParent(get("mere"),"F")
			if registrationKey(r.Ref)=="" && r.DOB=="" {return nil,fmt.Errorf("CEDIA CSV row %d lacks registration and birth date",rowNo)}
			r.ID=expoID(r,"csv","")
			if e=validateRecord(r);e!=nil{return nil,fmt.Errorf("CEDIA CSV row %d: %w",rowNo,e)}
			records=append(records,r)
			if len(records)>50000{return nil,errors.New("too many rows")}
		}
		if len(records)==0{return nil,errors.New("no Boxer records in CEDIA CSV")}
		return records,nil
	}
	return nil,errors.New("unrecognised CEDIA CSV: use race, nom du chien, LOF, date de naissance, sexe, père, mère or the standard Boxer Index CSV format")
}
