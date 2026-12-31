package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/temoto/robotstxt"
	"golang.org/x/net/html"
)

func dutchSearchFixture(rows string, n int) *html.Node {
	if n == 0 {
		doc, _ := html.Parse(strings.NewReader(`<table id="tblResults"><tbody><tr><td colspan="5" class="dataTables_empty">Geen resultaten om weer te geven, gebruik de zoekvelden om te zoeken</td></tr></tbody></table><div id="tblResults_info"></div>`))
		return doc
	}
	markup := fmt.Sprintf(`<table id="tblResults"><thead><tr><th>Stamboeknr.</th><th>Naam</th><th>Geslacht</th><th>Geboortedatum</th><th>Ras</th></tr></thead><tbody>%s</tbody></table><div id="tblResults_info">1 tot %d van %d resultaten</div>`, rows, n, n)
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		panic(err)
	}
	return doc
}

const dutchRootRow = `<tr id="1"><td>12345</td><td>Example Boxer</td><td>Reu</td><td>10-02-2020</td><td>Boxer Geel</td></tr>`
const dutchChildRow = `<tr id="4"><td>34567</td><td>Example Child</td><td>Teef</td><td>12-01-2024</td><td>Boxer Geel</td></tr>`
const dutchOtherRow = `<tr id="99"><td>66666</td><td>Example Boxer</td><td>Reu</td><td>10-02-2021</td><td>Boxer Geel</td></tr>`
const dutchNonBoxerRow = `<tr id="98"><td>77777</td><td>Example Boxer</td><td>Reu</td><td>10-02-2020</td><td>Beagle</td></tr>`

func TestDutchSearchIdentity(t *testing.T) {
	doc := dutchSearchFixture(dutchRootRow+dutchOtherRow+dutchNonBoxerRow, 3)
	if _, e := dutchSearchCandidates(doc, Dog{Name: "Example Boxer"}, false); e == nil {
		t.Fatal("ambiguous name accepted")
	}
	d := Dog{Name: "Example Boxer", DOB: "2020-02-10"}
	found, e := dutchSearchCandidates(doc, d, false)
	if e != nil || len(found) != 1 || found["1"].ID != "1" {
		t.Fatalf("date disambiguation: %+v %v", found, e)
	}
	d = Dog{Name: "Another spelling", Registrations: []Ref{{Registry: "NHSB", Registration: "12345"}}}
	found, e = dutchSearchCandidates(doc, d, true)
	if e != nil || len(found) != 1 || found["1"].ID != "1" {
		t.Fatalf("registration match: %+v %v", found, e)
	}
	d = Dog{Name: "Example Boxer", Registrations: []Ref{{Registry: "NHSB", Registration: "not-matching"}}}
	found, e = dutchSearchCandidates(doc, d, false)
	if e != nil || len(found) != 0 {
		t.Fatal("conflicting registration accepted")
	}
	found, e = dutchSearchCandidates(dutchSearchFixture("", 0), Dog{Name: "Example Boxer"}, false)
	if e != nil || len(found) != 0 {
		t.Fatal("empty results not recognised")
	}
	multi, _ := html.Parse(strings.NewReader(`<table id="tblResults"></table><div id="tblResults_info">1 tot 10 van 20 resultaten</div>`))
	if _, e = dutchSearchCandidates(multi, d, false); e == nil {
		t.Fatal("incomplete results accepted")
	}
	if verifyDutchSearchResult(Ref{ID: "1", Name: "Example Boxer", Registry: "NHSB", Registration: "12345"}, Record{Ref: Ref{ID: "1", Name: "Example Boxer", Registry: "NHSB", Registration: "54321"}}) == nil {
		t.Fatal("wrong fetched profile accepted")
	}
}
func TestDutchLookupAutomatic(t *testing.T) {
	ctx := context.Background()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "User-agent: *\n")
			return
		}
		requests++
		if r.URL.Path != dutchDetails+"1" {
			t.Errorf("unexpected detail path %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, dutchFixture)
	}))
	defer server.Close()
	var queries []string
	s := &PublicRegistry{Info: registryDirectory[2], Origin: server.URL, Client: newConnector("", "").Client, Gate: &sourceGate{Pacing: sourcePacing{time.Millisecond, time.Millisecond}}, dutchSearchPage: func(_ context.Context, q string) (*html.Node, error) {
		queries = append(queries, q)
		return dutchSearchFixture(dutchRootRow+dutchOtherRow, 2), nil
	}}
	found, e := s.lookup(ctx, Dog{Name: "Example Boxer", Registrations: []Ref{{Registry: "nhsb", Registration: "12345"}}}, map[string]map[string]bool{}, nil)
	if e != nil || len(found) != 1 || requests != 1 || strings.Join(queries, ",") != "12345" {
		t.Fatalf("registration: %+v %v %v %d", found, e, queries, requests)
	}
	found, e = s.lookup(ctx, Dog{Name: "Example Boxer", DOB: "2020-02-10"}, nil, nil)
	if e != nil || len(found) != 1 || requests != 2 || queries[1] != "Example Boxer" {
		t.Fatalf("name: %+v %v %v", found, e, queries)
	}
	_, e = s.lookup(ctx, Dog{Name: "Example Boxer"}, nil, nil)
	if e == nil || requests != 2 {
		t.Fatal("ambiguous search fetched profile")
	}
	found, e = s.lookup(ctx, Dog{Name: "Example Boxer"}, map[string]map[string]bool{dutchSource: {"1": true}}, nil)
	if e != nil || len(found) != 1 || len(queries) != 3 || requests != 3 {
		t.Fatal("known ID did not skip search")
	}
}
func TestDutchBrowserPolicy(t *testing.T) {
	robots, e := robotstxt.FromString("User-agent: *\nDisallow: /private\n")
	if e != nil {
		t.Fatal(e)
	}
	b := dutchBrowser{registry: &PublicRegistry{Origin: dutchOrigin, robots: robots}}
	for _, x := range []string{"https://example.com/a", "https://www.dutchdogdata.nl/private", "http://www.dutchdogdata.nl/Home/Search"} {
		if b.allowed(x, "XHR") {
			t.Fatalf("allowed %s", x)
		}
	}
	if !b.allowed(dutchOrigin+"/Home/Search", "Document") || b.allowed(dutchOrigin+"/photo", "Image") {
		t.Fatal("request policy incorrect")
	}
}

func TestDutchAutomaticOffspringIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	childProfile := `<h1>Example Child</h1><table><tr><td>Stamboeknummer:</td><td>34567</td></tr><tr><td>Ras / Variëteit:</td><td>Boxer Geel</td></tr><tr><td>Geslacht:</td><td>Teef</td></tr><tr><td>Geboortedatum:</td><td>12-01-2024</td></tr></table><table id="tblNakomelingen"><tr><th>Naam</th><th>Stamboeknummer</th><th>Geboortedatum</th><th>Ras / Variëteit</th><th>Kleur</th><th>Geslacht</th></tr><tr><td>Example Grandchild</td><td>45678</td><td>12-01-2026</td><td>Boxer Geel</td><td>GEEL</td><td>Reu</td></tr></table>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "User-agent: *\n")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case dutchDetails + "1":
			fmt.Fprint(w, dutchFixtureWithIDs())
		case dutchDetails + "4":
			fmt.Fprint(w, childProfile)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	var queries []string
	s := &PublicRegistry{Info: registryDirectory[2], Origin: server.URL, Client: newConnector("", "").Client, Gate: &sourceGate{DB: db, ID: 4, Pacing: sourcePacing{time.Millisecond, time.Millisecond}}, dutchSearchPage: func(_ context.Context, q string) (*html.Node, error) {
		queries = append(queries, q)
		switch q {
		case "Example Boxer":
			return dutchSearchFixture(dutchRootRow, 1), nil
		case "34567":
			return dutchSearchFixture(dutchChildRow, 1), nil
		default:
			return dutchSearchFixture("", 0), nil
		}
	}}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	tx, e := db.BeginTx(ctx, nil)
	must(e)
	root, e := resolve(ctx, tx, "", Ref{Name: "Example Boxer"}, 0)
	must(e)
	must(putRoot(ctx, tx, Root{DogID: root, Offspring: true, OffspringLimit: 2, Enabled: true, RefreshHours: 168}))
	must(startRun(ctx, tx, root))
	must(tx.Commit())
	w := Worker{DB: db, Registries: []*PublicRegistry{s}}
	for i := 0; i < 10; i++ {
		j, e := w.claim(ctx)
		if e == sql.ErrNoRows {
			break
		}
		must(e)
		must(w.process(ctx, j))
	}
	var count int
	must(db.QueryRow("SELECT count(*) FROM dogs").Scan(&count))
	if count != 3 {
		t.Fatalf("expected root, child, grandchild; got %d", count)
	}
	var seedCount int
	must(db.QueryRow("SELECT count(*) FROM registry_seeds").Scan(&seedCount))
	if seedCount != 0 {
		t.Fatal("manual seed required")
	}
	var childURL int
	must(db.QueryRow("SELECT count(*) FROM source_locations WHERE source=$1 AND location=$2", dutchSource, server.URL+dutchDetails+"4").Scan(&childURL))
	if childURL == 0 {
		t.Fatal("missing individual child profile provenance")
	}
	// The numeric ID from the parent table makes a new search for its child unnecessary.
	if len(queries) == 0 || queries[0] != "Example Boxer" || strings.Contains(strings.Join(queries, ","), "34567") {
		t.Fatalf("unexpected queries %v", queries)
	}
}

func TestDutchBrowserRenderedSearch(t *testing.T) {
	if os.Getenv("TEST_CHROMIUM") != "1" {
		t.Skip("set TEST_CHROMIUM=1 with working Chromium or an isolated browser service to test browser integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	controls := `<div id="searchBox"><input class="query-form-control"><button class="btn-search">Zoeken</button></div>`
	script := `<script>document.querySelector('.btn-search').onclick=()=>{const q=document.querySelector('.query-form-control').value;if(location.pathname==='/'){location.href='/Home/Search?q='+encodeURIComponent(q);return;}draw(q);};function draw(q){const p=document.querySelector('#tblResults_processing');p.style.display='block';fetch('/results',{method:'POST',headers:{'Content-Type':'application/x-www-form-urlencoded'},body:'q='+encodeURIComponent(q)}).then(r=>r.json()).then(data=>{document.querySelector('#tblResults tbody').innerHTML=data.rows;document.querySelector('#tblResults_info').textContent=data.info;p.style.display='none';});}if(location.pathname!=='/')draw(new URLSearchParams(location.search).get('q'));</script>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "User-agent: *\n")
		case "/":
			w.Header().Set("Content-Type", "text/html")
			http.SetCookie(w, &http.Cookie{Name: "fixture", Value: "valid", Path: "/"})
			fmt.Fprint(w, controls+script)
		case "/Home/Search":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, controls+`<table id="tblResults"><thead><tr><th>Stamboeknr.</th><th>Naam</th><th>Geslacht</th><th>Geboortedatum</th><th>Ras</th></tr></thead><tbody></tbody></table><div id="tblResults_info"></div><div id="tblResults_processing">Bezig...</div>`+script)
		case "/results":
			cookie, err := r.Cookie("fixture")
			if err != nil || cookie.Value != "valid" || r.Method != "POST" || r.ParseForm() != nil {
				t.Error("fixture request lost cookie or POST data")
				w.WriteHeader(400)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			rows, info := dutchRootRow, "1 tot 1 van 1 resultaten"
			if r.Form.Get("q") == `not a "dog"` {
				rows, info = `<tr><td colspan="5" class="dataTables_empty">Geen resultaten om weer te geven, gebruik de zoekvelden om te zoeken</td></tr>`, ""
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"rows": rows, "info": info})
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	s := &PublicRegistry{Origin: server.URL, Client: newConnector("", "").Client, Gate: &sourceGate{Pacing: sourcePacing{time.Millisecond, time.Millisecond}}}
	if e := s.ensureRobots(ctx); e != nil {
		t.Fatal(e)
	}
	b, e := newDutchBrowser(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	defer b.close()
	if e = s.browserAction(ctx, b.open); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{`not a "dog"`, "Example Boxer"} {
		var doc *html.Node
		if e = s.browserAction(ctx, func(c context.Context) error { var err error; doc, err = b.search(c, q); return err }); e != nil {
			t.Fatal(e)
		}
		found, e := dutchSearchCandidates(doc, Dog{Name: "Example Boxer"}, false)
		if e != nil || (q == `not a "dog"` && len(found) != 0) || (q == "Example Boxer" && len(found) != 1) {
			t.Fatalf("search %s: %v %v", q, found, e)
		}
	}
}
