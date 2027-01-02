package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/temoto/robotstxt"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const registryAgent = "Boxer-Index"
const registryUA = registryAgent + " (+https://github.com/Steve-N-com/boxer-index)"

// Only these fixed public origins are contacted, never arbitrary record URLs.
// Direct access is opt-in after checking each provider's permission and terms.
type RegistryInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	Capability string `json:"capability"`
	TermsURL   string `json:"terms_url,omitempty"`
	Enabled    bool   `json:"enabled"`
}

var registryDirectory = []RegistryInfo{
	{ID: "boxeren", Name: "Boxeren.dk", URL: "https://database.boxeren.dk/search.php", Capability: "Name search, ancestors and offspring"},
	{ID: "boxer-klubben", Name: "Boxer-klubben (Denmark)", URL: "https://www.boxer-klubben.dk/boxer/avlsdatabase/default.asp", Capability: "Registration lookup, ancestors and linked offspring"},
	{ID: "dutch-dog-data", Name: "Dutch Dog Data", URL: "https://www.dutchdogdata.nl/home", Capability: "Name and registration search, linked ancestors and listed offspring"},
	{ID: baSource, Name: "The Breed Archive", URL: baOrigin+baHome, Capability: "Experimental Chromium name/registration search, direct parents and verified offspring; written permission required; live interface unverified", TermsURL: baTerms},
	{ID: "pedigree-database", Name: "Pedigree Database", URL: "https://www.pedigreedatabase.com/boxer/search.html", Capability: "Not enabled: written permission required"},
	{ID: "pedigree-online", Name: "Pedigree Online", URL: "https://dogs.pedigreeonline.com/breeds/boxer", Capability: "Experimental Chromium name/registration search, ancestors and offspring; written permission required", TermsURL: "https://dogs.pedigreeonline.com/terms"},
	{ID: "pedigree-database-com", Name: "Pedigree-database.com", URL: "https://pedigree-database.com/boxer", Capability: "Not implemented: permission and interface unverified"},
	{ID: "zisonline", Name: "ZISonline", URL: "https://www.bk-muenchen.de/zucht/zisonline/", Capability: "Not public: subscription/login"},
	{ID: "bol", Name: "Boxer Club Italia BOL", URL: "https://www.boxerclubitalia.it/?Area_Soci___BOL=", Capability: "Not public: membership/login"},
	{ID: cdfSource, Name: "Chiens de France", URL: cdfOrigin+cdfDirectory, Capability: "Experimental name search, known profile URLs and direct parents; permission required; no verified offspring listing", TermsURL: cdfOrigin+"/legal"},
	{ID: sccSource, Name: "Centrale Canine — LOF Select", URL: sccOrigin+sccSearchPath, Capability: "Experimental Chromium name/LOF search, direct parents and descendants; permission required; live interface unverified"},
	{ID: afSource, Name: "Association Française du Boxer (AFBoxer)", URL: afOrigin, Capability: "Experimental public stud and litter name/LOF matching, direct parents and identifiable offspring; permission required"},
	{ID: ibcSource, Name: "Internationaler Boxer-Club (Germany)", URL: ibcOrigin+ibcStuds, Capability: "Public stud catalogue, name/explicit registration matching, direct parents and breeding-list mentions; permission required"},
	{ID: munichSource, Name: "Boxer-Klub München — public offers", URL: munichOrigin+munichOffers, Capability: "Current puppy offer parent-name evidence; experimental, permission required"},
	{ID: northernSource, Name: "Northern Boxer Club — UK CC Records", URL: northernOrigin+northernPath, Capability: "Chromium name search, linked parents and identifiable show-record offspring; permission required"},
	{ID: councilSource, Name: "UK Boxer Breed Council — Heart List", URL: councilOrigin+councilPath, Capability: "Chromium name search and linked dog identities; supplementary source, permission required"},
	{ID: cediaSource, Name: "CEDIA — exhibitions", URL: cediaOrigin, Capability: "Selected Boxer show catalogues and annual indexes: name/registration and reverse parent evidence; permission required"},
	{ID: afExhibitionSource, Name: "AFBoxer — historical exhibitions", URL: afOrigin+"/Expositions/expos.php", Capability: "Selected historical HTML catalogues and annual indexes: name/registration and reverse parent evidence; permission required"},
	{ID: sccExpoSource, Name: "SCC Expo — electronic catalogues", URL: sccExpoOrigin+"/fr-FR/Home/Catalog/", Capability: "Experimental Chromium selected public event catalogues and profiles; permission required"},
	{ID:wdSource, Name:"Working-Dog", URL:wdOrigin, Capability:"Experimental Chromium name/studbook search, direct parents and explicitly listed offspring; permission required; live interface unverified"},
	{ID: breederSource, Name: "Independent Boxer breeder archives", Capability: "Selected named litters and pedigree tables; permission required"},
}

type PublicRegistry struct {
	archiveURLs []string
	archiveCache map[string]archiveIndex
	breederArchives []breederArchive
	afExtraURLs []string
	exhibitionURLs []string
	exhibitionCache map[string]exhibitionPage
	Info            RegistryInfo
	Origin          string
	Client          *http.Client
	Gate            *sourceGate
	robots          *robotstxt.RobotsData
	robotsUntil     time.Time
	crawlDelay      time.Duration
	dutchSearchPage func(context.Context, string) (*html.Node, error)
	afCache map[string]afPage
}

func configureRegistries(db *sql.DB, pacing sourcePacing, value string) ([]*PublicRegistry, []RegistryInfo, error) {
	infos := append([]RegistryInfo(nil), registryDirectory...)
	var result []*PublicRegistry
	for _, id := range strings.Split(value, ",") {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		index, origin, gateID := 0, "", 0
		var catalogueEnv, archiveEnv string
		switch id {
		case "boxeren":
			origin, gateID = "https://database.boxeren.dk", 2
		case "boxer-klubben":
			index, origin, gateID = 1, "https://www.boxer-klubben.dk", 3
		case dutchSource:
			index, origin, gateID = 2, dutchOrigin, 4
		case baSource:
			if os.Getenv("BREED_ARCHIVE_AUTHORISED")!="true"{
				return nil,nil,errors.New("Breed Archive terms prohibit automated retrieval; set BREED_ARCHIVE_AUTHORISED=true only after obtaining written permission")
			}
			index,origin,gateID=3,baOrigin,17
		case pedigreeOnlineSource:
			if os.Getenv("PEDIGREE_ONLINE_AUTHORISED") != "true" {
				return nil, nil, errors.New("Pedigree Online terms restrict automated retrieval; set PEDIGREE_ONLINE_AUTHORISED=true only after obtaining written permission")
			}
			index, origin, gateID = 5, pedigreeOnlineOrigin, 5
		case cdfSource:
			if os.Getenv("CHIENS_DE_FRANCE_AUTHORISED") != "true" {
				return nil, nil, errors.New("Chiens de France automated retrieval requires permission; set CHIENS_DE_FRANCE_AUTHORISED=true only after obtaining it")
			}
			index, origin, gateID = 9, cdfOrigin, 6
		case sccSource:
			if os.Getenv("CENTRALE_CANINE_AUTHORISED") != "true" {
				return nil, nil, errors.New("Centrale Canine automated retrieval requires permission; set CENTRALE_CANINE_AUTHORISED=true only after obtaining it")
			}
			index, origin, gateID = 10, sccOrigin, 7
		case afSource:
			if os.Getenv("AFBOXER_AUTHORISED") != "true" {
				return nil, nil, errors.New("AFBoxer automated retrieval requires permission; set AFBOXER_AUTHORISED=true only after obtaining it")
			}
			index, origin, gateID = 11, afOrigin, 8
		case ibcSource:
			if os.Getenv("IBC_AUTHORISED")!="true"{return nil,nil,errors.New("IBC automated retrieval requires permission; set IBC_AUTHORISED=true only after obtaining it")}
			index,origin,gateID=12,ibcOrigin,9
		case munichSource:
			if os.Getenv("BOXER_KLUB_MUENCHEN_AUTHORISED")!="true"{return nil,nil,errors.New("Munich automated retrieval requires permission; set BOXER_KLUB_MUENCHEN_AUTHORISED=true only after obtaining it")}
			index,origin,gateID=13,munichOrigin,10
		case northernSource:
			if os.Getenv("NORTHERN_BOXER_CLUB_AUTHORISED")!="true"{return nil,nil,errors.New("Northern Boxer Club automated retrieval requires permission; set NORTHERN_BOXER_CLUB_AUTHORISED=true only after obtaining it")}
			index,origin,gateID=14,northernOrigin,11
		case councilSource:
			if os.Getenv("UK_BOXER_BREED_COUNCIL_AUTHORISED")!="true"{return nil,nil,errors.New("UK Boxer Breed Council automated retrieval requires permission; set UK_BOXER_BREED_COUNCIL_AUTHORISED=true only after obtaining it")}
			index,origin,gateID=15,councilOrigin,12
		case cediaSource:
			if os.Getenv("CEDIA_AUTHORISED")!="true" {return nil,nil,errors.New("CEDIA automated retrieval requires permission; set CEDIA_AUTHORISED=true only after obtaining it")}
			index,origin,gateID,catalogueEnv=16,cediaOrigin,13,"CEDIA_CATALOGUES"
			archiveEnv="CEDIA_ARCHIVES"
		case afExhibitionSource:
			if os.Getenv("AFBOXER_AUTHORISED")!="true" {return nil,nil,errors.New("AFBoxer automated retrieval requires permission; set AFBOXER_AUTHORISED=true only after obtaining it")}
			index,origin,gateID,catalogueEnv=17,afOrigin,8,"AFBOXER_EXHIBITION_CATALOGUES"
			archiveEnv="AFBOXER_EXHIBITION_ARCHIVES"
		case sccExpoSource:
			if os.Getenv("SCC_EXPO_AUTHORISED")!="true" {return nil,nil,errors.New("SCC Expo automated retrieval requires permission; set SCC_EXPO_AUTHORISED=true only after obtaining it")}
			index,origin,gateID,catalogueEnv=18,sccExpoOrigin,14,"SCC_EXPO_CATALOGUES"
		case wdSource:
			if os.Getenv("WORKING_DOG_AUTHORISED")!="true"{return nil,nil,errors.New("Working-Dog automated retrieval requires permission; set WORKING_DOG_AUTHORISED=true only after obtaining it")}
			index,origin,gateID=19,wdOrigin,15
		case breederSource:
			if os.Getenv("BREEDER_ARCHIVES_AUTHORISED")!="true"{return nil,nil,errors.New("independent breeder automated retrieval requires permission; set BREEDER_ARCHIVES_AUTHORISED=true only after obtaining it")}
			index,gateID=20,16
		default:
			return nil, nil, fmt.Errorf("unsupported PUBLIC_REGISTRIES entry %q", id)
		}
		if infos[index].Enabled {
			continue
		}
		var catalogues, archives []string
		var err error
		if archiveEnv!="" {
			archives,err=archiveConfig(id,os.Getenv(archiveEnv))
			if err!=nil{return nil,nil,err}
		}
		if catalogueEnv!="" && (len(archives)==0 || strings.TrimSpace(os.Getenv(catalogueEnv))!="") {
			catalogues,err=exhibitionConfig(id,os.Getenv(catalogueEnv))
			if err!=nil{return nil,nil,err}
		}
		infos[index].Enabled = true
		registry:=&PublicRegistry{archiveURLs:archives,exhibitionURLs:catalogues, Info:infos[index], Origin:origin, Client:newConnector("","").Client, Gate:&sourceGate{DB:db,Pacing:pacing,ID:gateID}}
		if id==breederSource {
			registry.breederArchives,err=breederConfig(os.Getenv("BREEDER_ARCHIVES"),registry.Gate,registry.Info)
			if err!=nil{return nil,nil,err}
		}
		if id==afSource {
			registry.afExtraURLs,err=afExtraConfig(os.Getenv("AFBOXER_LITTER_CATALOGUES"))
			if err!=nil{return nil,nil,err}
		}
		result=append(result,registry)
	}
	return result, infos, nil
}

// Robots rules are checked before every page (cached for at most 24 hours).
// A missing robots.txt is acceptable; unreadable or denied robots.txt is not.
func (s *PublicRegistry) get(ctx context.Context, path string, q url.Values) (*html.Node, error) {
	if err := s.ensureRobots(ctx); err != nil {
		return nil, err
	}
	u, err := url.Parse(s.Origin + path)
	if err != nil {
		return nil, err
	}
	u.RawQuery = q.Encode()
	if !s.robotsAllows(u.RequestURI()) {
		logger(ctx).Warn("registry request denied by robots policy","source",s.Info.ID,"operation",registryOperation(path))
		return nil, errors.New("robots.txt disallows lookup")
	}
	return s.request(ctx, path, q, false)
}

func (s *PublicRegistry) ensureRobots(ctx context.Context) error {
	if time.Now().After(s.robotsUntil) {
		_, err := s.request(ctx, "/robots.txt", nil, true)
		return err
	}
	return nil
}
func (s *PublicRegistry) robotsAllows(path string) bool {
	return s.robots == nil || s.robots.FindGroup(registryAgent).Test(path)
}

func (s *PublicRegistry) request(ctx context.Context, path string, q url.Values, robots bool) (doc *html.Node, err error) {
	l:=logger(ctx).With("source",s.Info.ID,"operation",registryOperation(path))
	started:=time.Now()
	status:=0
	l.Info("registry HTTP request started")
	defer func(){
		if err!=nil{l.Warn("registry HTTP request failed","status",status,"duration",time.Since(started),"error",safeLogError(err))}else{l.Info("registry HTTP request completed","status",status,"duration",time.Since(started))}
	}()

	u, e := url.Parse(s.Origin + path)
	if e != nil {
		return nil, e
	}
	u.RawQuery = q.Encode()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("User-Agent", registryUA)
	if robots {
		req.Header.Set("Accept", "text/plain")
	} else {
		req.Header.Set("Accept", "text/html")
	}
	reservation, e := s.Gate.acquire(ctx)
	if e != nil {
		return nil, e
	}
	delay, failures := s.crawlDelay, 0
	defer func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if e := s.Gate.finish(c, reservation, delay, failures); e != nil {
			doc = nil
			err = errors.Join(err, e)
		}
	}()
	resp, e := traceHTTPDo(ctx,s.Client,req,s.Info.ID,"http")
	if e != nil {
		l.Warn("registry network error","error",safeLogError(e))
		failures, delay = sourceBackoff(reservation.failures, 0, 0)
		delay = max(delay, s.crawlDelay)
		return nil, errors.New("registry network request failed")
	}
	defer resp.Body.Close()
	status=resp.StatusCode
	if resp.StatusCode == 404 {
		if robots {
			s.robots = nil
			s.robotsUntil = time.Now().Add(24 * time.Hour)
		}
		return nil, nil
	}
	if resp.StatusCode != 200 {
		failures, delay = sourceBackoff(reservation.failures, resp.StatusCode, retryAfter(resp.Header.Get("Retry-After"), time.Now()))
		delay = max(delay, s.crawlDelay)
		return nil, fmt.Errorf("registry HTTP %d; cooling down", resp.StatusCode)
	}
	limit := int64(4 << 20)
	if robots {
		limit = 512 << 10
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil || int64(len(data)) > limit {
		return nil, errors.New("registry response unreadable or too large")
	}
	if robots {
		media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if media != "text/plain" {
			return nil, errors.New("robots.txt was not plain text")
		}
		r, e := robotstxt.FromBytes(data)
		if e != nil {
			return nil, fmt.Errorf("invalid robots.txt: %w", e)
		}
		s.robots = r
		s.robotsUntil = time.Now().Add(24 * time.Hour)
		s.crawlDelay = r.FindGroup(registryAgent).CrawlDelay
		delay = max(delay, s.crawlDelay)
		return nil, nil
	}
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if media != "text/html" && media != "application/xhtml+xml" {
		return nil, errors.New("registry response is not HTML")
	}
	reader, e := charset.NewReader(strings.NewReader(string(data)), resp.Header.Get("Content-Type"))
	if e != nil {
		return nil, e
	}
	return html.Parse(reader)
}

func attr(n *html.Node, k string) string {
	if n != nil {
		for _, a := range n.Attr {
			if a.Key == k {
				return a.Val
			}
		}
	}
	return ""
}
func hasClass(n *html.Node, c string) bool {
	for _, v := range strings.Fields(attr(n, "class")) {
		if v == c {
			return true
		}
	}
	return false
}
func nodes(n *html.Node, p func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	var visit func(*html.Node)
	visit = func(x *html.Node) {
		if x == nil {
			return
		}
		if x.Type == html.ElementNode && p(x) {
			out = append(out, x)
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(n)
	return out
}
func first(n *html.Node, p func(*html.Node) bool) *html.Node {
	xs := nodes(n, p)
	if len(xs) > 0 {
		return xs[0]
	}
	return nil
}
func tag(n *html.Node, t string) *html.Node {
	return first(n, func(x *html.Node) bool { return x.Data == t })
}
func class(n *html.Node, c string) *html.Node {
	return first(n, func(x *html.Node) bool { return hasClass(x, c) })
}
func elementID(n *html.Node, id string) *html.Node {
	return first(n, func(x *html.Node) bool { return attr(x, "id") == id })
}
func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x == nil || x.Type == html.ElementNode && (x.Data == "script" || x.Data == "style") {
			return
		}
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
			b.WriteByte(' ')
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

var numericID = regexp.MustCompile(`^[0-9]{1,15}$`)
var clubID = regexp.MustCompile(`^[A-Za-z0-9/ -]{1,50}$`)
var registrationPattern = regexp.MustCompile(`(?i)^(NHSB|LOSH|LOE|DBZB|DZB|VDH/DZB|DK|SE|FI|NO|AKC|KCSB|KC|LOF|ROI|LOI)\s*([0-9][A-Za-z0-9/ -]*)$`)

func registration(r *Ref, value string) {
	m := registrationPattern.FindStringSubmatch(strings.TrimSpace(value))
	if len(m) == 3 {
		r.Registry = strings.ToUpper(m[1])
		r.Registration = strings.TrimSpace(m[2])
		if r.Registry == "DBZB" {
			r.Registry = "DZB"
		}
	}
}
func registryDate(s string) string {
	for _, layout := range []string{"02.01.2006", "02-01-2006", "2006-01-02", "2.1.2006"} {
		if t, e := time.Parse(layout, s); e == nil {
			return t.Format("2006-01-02")
		}
	}
	return ""
}
func registrySex(s string) string {
	switch strings.ToLower(s) {
	case "han", "male", "m", "reu":
		return "M"
	case "tæve", "female", "f", "teef":
		return "F"
	}
	return ""
}
// Dutch kennel names may use the abbreviation v.d. for van de. Treat
// these spellings as a search hint, never a name-only identity anchor.
var boxerenAbbreviation = regexp.MustCompile(`(?i)\bv\.\s*d\.\s*`)
var boxerenExpanded = regexp.MustCompile(`(?i)\bvan\s+de\s+`)

func boxerenNameKey(name string) string {
	return normalize(boxerenAbbreviation.ReplaceAllString(name, "van de "))
}

func boxerenAlternateName(name string) string {
	if boxerenAbbreviation.MatchString(name) {
		return boxerenAbbreviation.ReplaceAllString(name, "van de ")
	}
	return boxerenExpanded.ReplaceAllString(name, "v.d. ")
}

func boxerenAliasMatch(d Dog, r Ref) bool {
	return normalize(d.Name) != normalize(r.Name) &&
		boxerenNameKey(d.Name) == boxerenNameKey(r.Name) &&
		d.DOB != "" && d.DOB == r.DOB && poCompatible(d, r)
}

func boxerenRef(a *html.Node) *Ref {
	if a == nil {
		return nil
	}
	u, e := url.Parse(attr(a, "href"))
	if e != nil || u.Host != "" || u.Scheme != "" || strings.TrimPrefix(u.Path, "/") != "hund.php" {
		return nil
	}
	id := u.Query().Get("hid")
	name := nodeText(a)
	if !numericID.MatchString(id) || normalize(name) == "" || len(name) > 300 {
		return nil
	}
	return &Ref{ID: id, Name: name}
}
func boxerenProfile(doc *html.Node, id, origin string, includeChildren bool) (Record, []Sourced, error) {
	h := class(doc, "dog-name")
	if h == nil {
		return Record{}, nil, errors.New("Boxeren profile structure not recognised")
	}
	r := Record{Ref: Ref{ID: id, Name: nodeText(h)}, URL: origin + "/hund.php?hid=" + url.QueryEscape(id)}
	registration(&r.Ref, nodeText(class(h.Parent, "registration")))
	for _, row := range nodes(doc, func(n *html.Node) bool { return hasClass(n, "info-row") }) {
		v := nodeText(class(row, "info-value"))
		switch nodeText(class(row, "info-label")) {
		case "Born":
			r.DOB = registryDate(v)
		case "Gender":
			r.Sex = registrySex(v)
		case "Colour":
			r.Colour = v
		}
	}
	ped := elementID(doc, "pedigree")
	if ped == nil {
		return r, nil, errors.New("Boxeren pedigree section missing")
	}
	parents := nodes(ped, func(n *html.Node) bool { return n.Data == "td" && attr(n, "rowspan") == "8" })
	if len(parents) == 2 {
		r.Sire = boxerenRef(class(parents[0], "pedigree-name"))
		r.Dam = boxerenRef(class(parents[1], "pedigree-name"))
	} else if len(parents) != 0 {
		return r, nil, errors.New("Boxeren pedigree layout changed")
	}
	if e := validateRecord(r); e != nil {
		return r, nil, e
	}
	if !includeChildren {
		return r, nil, nil
	}
	offspring, err := boxerenOffspring(doc, r, origin)
	return r, offspring, err
}

func boxerenOffspring(doc *html.Node, r Record, origin string) ([]Sourced, error) {
	section := elementID(doc, "offspring")
	if section == nil {
		return nil, errors.New("Boxeren offspring section missing")
	}
	var children []Sourced
	seen := map[string]bool{}
	for _, year := range nodes(section, func(n *html.Node) bool { return n.Data == "details" && hasClass(n, "offspring-year") }) {
		for _, row := range nodes(year, func(n *html.Node) bool { return n.Data == "tr" }) {
			cells := nodes(row, func(n *html.Node) bool { return n.Data == "td" })
			if len(cells) == 0 {
				continue
			}
			if len(cells) < 4 {
				return nil, errors.New("Boxeren offspring table changed")
			}
			ref := boxerenRef(tag(cells[1], "a"))
			if ref == nil || ref.ID == r.ID || seen[ref.ID] {
				continue
			}
			seen[ref.ID] = true
			ref.DOB = registryDate(nodeText(cells[0]))
			ref.Sex = registrySex(nodeText(cells[3]))
			child := Record{Ref: *ref, Colour: nodeText(cells[2]), URL: origin + "/hund.php?hid=" + url.QueryEscape(ref.ID)}
			parent := r.Ref
			switch r.Sex {
			case "M":
				child.Sire = &parent
			case "F":
				child.Dam = &parent
			default:
				return nil, errors.New("Boxeren parent sex unknown")
			}
			if e := validateRecord(child); e != nil {
				return nil, e
			}
			children = append(children, Sourced{Source: "boxeren", Record: child})
			if len(children) > 10000 {
				return nil, errors.New("Boxeren offspring limit exceeded")
			}
		}
	}
	if len(children) == 0 && !strings.HasPrefix(nodeText(class(section, "section-subtitle")), "0 offspring") {
		return nil, errors.New("Boxeren offspring list not recognised")
	}
	return children, nil
}

// Fetch only exact matching result cards, then a bounded number of profiles.
// A known source ID avoids a search and gives a stable anchor for ancestors.
func (s *PublicRegistry) lookup(ctx context.Context, d Dog, ids map[string]map[string]bool, children map[string][]Sourced) ([]Sourced, error) {
	if s.Info.ID == dutchSource {
		return s.dutchLookup(ctx, d, ids, children)
	}
	if s.Info.ID == pedigreeOnlineSource {
		return s.poLookup(ctx, d, ids, children)
	}
	if s.Info.ID == cdfSource {
		return s.cdfLookup(ctx, d, ids, children)
	}
	if s.Info.ID == sccSource {
		return s.sccLookup(ctx, d, ids, children)
	}
	if s.Info.ID == afSource {
		return s.afLookup(ctx, d, ids, children)
	}
	switch s.Info.ID {
	case wdSource:return s.wdLookup(ctx,d,ids,children)
	case baSource:return s.baLookup(ctx,d,ids,children)
	case cediaSource,afExhibitionSource,sccExpoSource:return s.exhibitionLookup(ctx,d,ids,children)
	case breederSource:return s.breederLookup(ctx,d,ids,children)
	case ibcSource:return s.ibcLookup(ctx,d,ids,children)
	case munichSource:return s.munichLookup(ctx,d,ids,children)
	case northernSource,councilSource:return s.ukLookup(ctx,d,ids,children)
	}
	var candidates []string
	for id := range ids[s.Info.ID] {
		if s.Info.ID == "boxeren" && numericID.MatchString(id) || s.Info.ID == "boxer-klubben" && clubID.MatchString(id) {
			candidates = append(candidates, id)
		}
	}
	if len(candidates) == 0 && s.Info.ID == "boxeren" {
		if len(strings.TrimSpace(d.Name)) < 2 {
			return nil, nil
		}
		names := []string{d.Name}
		if alternate := boxerenAlternateName(d.Name); alternate != d.Name {
			names = append(names, alternate)
		}
		seenIDs := map[string]bool{}
		for _, name := range names {
			doc, e := s.get(ctx, "/search.php", url.Values{"name": {name}, "lang": {"en"}})
			if e != nil { return nil, e }
			if doc == nil { return nil, errors.New("Boxeren search page missing") }
			for _, a := range nodes(doc, func(n *html.Node) bool { return n.Data == "a" && hasClass(n, "search-result-card") }) {
				resultName := nodeText(class(a, "search-result-name"))
				var candidate Ref
				registration(&candidate, nodeText(class(a, "search-result-registration")))
				sameReg := false
				for _, reg := range d.Registrations {
					if k := registrationKey(reg); k != "" && k == registrationKey(candidate) { sameReg = true }
				}
				if boxerenNameKey(resultName) != boxerenNameKey(d.Name) && !sameReg { continue }
				u, e := url.Parse(attr(a, "href"))
				if e == nil && u.Host == "" && u.Scheme == "" && strings.TrimPrefix(u.Path, "/") == "hund.php" && numericID.MatchString(u.Query().Get("hid")) {
					id := u.Query().Get("hid")
					if !seenIDs[id] { candidates = append(candidates, id); seenIDs[id] = true }
				}
			}
			if len(candidates) > 0 { break }
		}
	} else if len(candidates) == 0 {
		for _, reg := range d.Registrations {
			v := strings.ToUpper(reg.Registry) + strings.TrimSpace(reg.Registration)
			if strings.EqualFold(reg.Registry, "DZB") {
				v = "DBZB" + reg.Registration
			}
			if clubID.MatchString(v) {
				candidates = append(candidates, v)
			}
		}
	}
	if s.Info.ID == "boxeren" && len(candidates) > 2 {
		return nil, errors.New("multiple registry candidates; refine identity using registration or date of birth")
	}
	if len(candidates) > 6 {
		return nil, errors.New("too many registry profile identifiers for a bounded lookup")
	}
	var out []Sourced
	seen := map[string]bool{}
	for _, id := range candidates {
		if seen[id] {
			continue
		}
		seen[id] = true
		var r Record
		var doc *html.Node
		var err error
		if s.Info.ID == "boxeren" {
			doc, err = s.get(ctx, "/hund.php", url.Values{"hid": {id}, "lang": {"en"}})
			if err != nil { return out, err }
			if doc == nil { continue }
			r, _, err = boxerenProfile(doc, id, s.Origin, false)
		} else {
			doc, err = s.get(ctx, "/boxer/avlsdatabase/grunddata.asp", url.Values{"hundID": {id}})
			if err != nil { return out, err }
			if doc == nil { continue }
			r, err = clubProfile(doc, id, s.Origin)
		}
		if err != nil { return out, err }
		if normalize(r.Name) != normalize(d.Name) && !matches(d, r.Ref, s.Info.ID, ids) {
			continue
		}
		out = append(out, Sourced{Source: s.Info.ID, Record: r})
		if children != nil {
			var offspring []Sourced
			if s.Info.ID == "boxeren" {
				offspring, err = boxerenOffspring(doc, r, s.Origin)
			} else {
				offspring, err = clubOffspring(doc, r, s.Origin)
			}
			if err != nil { return out, err }
			children[id] = offspring
		}
	}
	return out, nil
}

func clubProfile(doc *html.Node, id, origin string) (Record, error) {
	// The public dog page has a heading followed by labelled Far/Mor, registration,
	// birth date and sex fields. Read only those fields, never owner/breeder data.
	fields := map[string]*html.Node{}
	for _, h := range nodes(doc, func(n *html.Node) bool { return n.Data == "h4" }) {
		switch nodeText(h) {
		case "Far", "Mor", "Stambogsnummer", "Født", "Køn", "Farve":
			fields[nodeText(h)] = h
		}
	}
	field := func(k string) string {
		h := fields[k]
		if h == nil {
			return ""
		}
		var b strings.Builder
		for n := h.NextSibling; n != nil; n = n.NextSibling {
			if n.Type == html.ElementNode && n.Data == "h4" {
				break
			}
			b.WriteString(nodeText(n))
			b.WriteByte(' ')
		}
		return strings.TrimSpace(b.String())
	}
	if fields["Stambogsnummer"] == nil || normalize(field("Stambogsnummer")) != normalize(id) {
		return Record{}, errors.New("Danish club profile registration not recognised")
	}
	// The closest earlier h3 to the Far section is the dog's name.
	var heading *html.Node
	for _, n := range nodes(doc, func(n *html.Node) bool { return n.Data == "h3" || n == fields["Far"] }) {
		if n == fields["Far"] {
			break
		}
		heading = n
	}
	name := ""
	if b := tag(heading, "b"); b != nil {
		for n := b.FirstChild; n != nil; n = n.NextSibling {
			if n.Type == html.ElementNode && n.Data == "br" {
				break
			}
			name += nodeText(n)
		}
	} else {
		name = nodeText(heading)
	}
	r := Record{Ref: Ref{ID: id, Name: strings.TrimSpace(name), DOB: registryDate(field("Født")), Sex: registrySex(field("Køn"))}, Colour: field("Farve"), URL: origin + "/boxer/avlsdatabase/grunddata.asp?hundID=" + url.QueryEscape(id)}
	registration(&r.Ref, field("Stambogsnummer"))
	parent := func(k string) *Ref {
		h := fields[k]
		if h == nil {
			return nil
		}
		for n := h.NextSibling; n != nil; n = n.NextSibling {
			if n.Type == html.ElementNode && n.Data == "h4" {
				break
			}
			a := tag(n, "a")
			if a == nil {
				continue
			}
			u, e := url.Parse(attr(a, "href"))
			if e != nil || u.Host != "" || u.Scheme != "" || !strings.HasSuffix(u.Path, "grunddata.asp") {
				continue
			}
			pid := u.Query().Get("hundID")
			if !clubID.MatchString(pid) {
				continue
			}
			p := &Ref{ID: pid, Name: nodeText(a)}
			registration(p, pid)
			if validRef(*p) == nil {
				return p
			}
		}
		return nil
	}
	r.Sire = parent("Far")
	r.Dam = parent("Mor")
	return r, validateRecord(r)
}

// Afkom is a separate labelled section of the public Grundinfo page. Empty
// lists omit the heading entirely. Do not follow pedigree/owner links.
func clubOffspring(doc *html.Node, parent Record, origin string) ([]Sourced, error) {
	heading := first(doc, func(n *html.Node) bool {
		return n.Data == "h4" && (nodeText(n) == "Afkom" || strings.HasPrefix(nodeText(n), "Afkom ("))
	})
	if heading == nil { return nil, nil }
	var out []Sourced
	seen := map[string]bool{}
	for n := heading.NextSibling; n != nil; n = n.NextSibling {
		if n.Type == html.ElementNode && n.Data == "h4" { break }
		for _, a := range nodes(n, func(x *html.Node) bool { return x.Data == "a" }) {
			u, err := url.Parse(attr(a, "href"))
			if err != nil || u.Host != "" || u.Scheme != "" || u.User != nil || u.Fragment != "" || (u.Path != "grunddata.asp" && u.Path != "/boxer/avlsdatabase/grunddata.asp") || len(u.Query()) != 1 { continue }
			id := u.Query().Get("hundID")
			if !clubID.MatchString(id) || id == parent.ID || seen[id] { continue }
			ref := Ref{ID: id, Name: nodeText(a)}
			registration(&ref, id)
			child := Record{Ref: ref, URL: origin+"/boxer/avlsdatabase/grunddata.asp?hundID="+url.QueryEscape(id)}
			p := parent.Ref
			switch parent.Sex {
			case "M": child.Sire = &p
			case "F": child.Dam = &p
			default: return nil, errors.New("Danish club offspring parent sex unknown")
			}
			if err := validateRecord(child); err != nil { return nil, err }
			seen[id] = true
			out = append(out, Sourced{Source: "boxer-klubben", Record: child})
			if len(out) > 10000 { return nil, errors.New("Danish club offspring limit exceeded") }
		}
	}
	if len(out) == 0 { return nil, errors.New("Danish club offspring section contains no recognised profile links") }
	return out, nil
}
