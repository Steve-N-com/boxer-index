package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

// Small fictional fixtures follow the public page structures, not copied dog records.
const boxerenFixture = `<html><body>
<div><h1 class="dog-name">Example Boxer</h1><div class="registration">NHSB12345</div></div>
<div class="info-row"><div class="info-label">Born</div><div class="info-value">10.02.2020</div></div>
<div class="info-row"><div class="info-label">Gender</div><div class="info-value">Male</div></div>
<div class="info-row"><div class="info-label">Colour</div><div class="info-value">Fawn</div></div>
<div id="pedigree"><table><tr><td rowspan="8"><a class="pedigree-name" href="hund.php?hid=2">Example Sire</a></td><td><a href="hund.php?hid=99">Unselected ancestor</a></td></tr>
<tr><td rowspan="8"><a class="pedigree-name" href="hund.php?hid=3">Example Dam</a></td></tr></table></div>
<div id="offspring"><div class="section-subtitle">1 offspring registered in this database</div><details class="offspring-year"><table><tbody><tr><td>12.01.2024</td><td><a href="hund.php?hid=4">Example Child</a></td><td>Brindle</td><td>Female</td></tr></tbody></table></details></div>
<a href="hund.php?hid=5">Unrelated dog</a><p>Owner Name</p></body></html>`

func TestBoxerenProfile(t *testing.T) {
	doc, e := html.Parse(strings.NewReader(boxerenFixture))
	if e != nil {
		t.Fatal(e)
	}
	r, c, e := boxerenProfile(doc, "1", "https://database.boxeren.dk", true)
	if e != nil || r.Name != "Example Boxer" || r.Registry != "NHSB" || r.Registration != "12345" || r.DOB != "2020-02-10" || r.Sire == nil || r.Sire.ID != "2" || r.Dam == nil || r.Dam.ID != "3" || len(c) != 1 || c[0].Record.ID != "4" || c[0].Record.Sire == nil || c[0].Record.Sire.ID != "1" {
		t.Fatalf("profile %+v children %+v err %v", r, c, e)
	}
	if strings.Contains(string(jsonBytes(r)), "Owner Name") {
		t.Fatal("owner data retained")
	}
	_, c, e = boxerenProfile(doc, "1", "https://database.boxeren.dk", false)
	if e != nil || len(c) != 0 {
		t.Fatal("offspring parsed without selection")
	}
}

func TestClubProfile(t *testing.T) {
	doc, e := html.Parse(strings.NewReader(`<div><h3><b>Example Boxer<br>CH, TITLE<br></b></h3><hr>
<h4>Far</h4><b>Ingen oplysninger</b><br>Ingen oplysninger<div></div>
<h4>Mor</h4><b><a href="grunddata.asp?hundID=LOE999">Example Dam</a></b><br>LOE999<div></div>
<h4>Ejer</h4><b>Owner Name</b><div></div><h4>Stambogsnummer</h4><b>NHSB12345</b><div></div>
<h4>Født</h4><b>10-02-2020</b><div></div><h4>Køn</h4><b>Han</b><div></div><h4>Farve</h4><b>Fawn</b><div></div><h4>Other</h4></div>`))
	if e != nil {
		t.Fatal(e)
	}
	r, e := clubProfile(doc, "NHSB12345", "https://www.boxer-klubben.dk")
	if e != nil || r.Name != "Example Boxer" || r.Sire != nil || r.Dam == nil || r.Dam.ID != "LOE999" || r.DOB != "2020-02-10" || r.Sex != "M" || r.Registration != "12345" || r.Colour != "Fawn" {
		t.Fatalf("record %+v err %v", r, e)
	}
	if _, e = clubProfile(doc, "NHSB98765", "https://www.boxer-klubben.dk"); e == nil {
		t.Fatal("wrong registration accepted")
	}
}

func TestPublicRegistryTargetedLookup(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.UserAgent() != registryUA {
			t.Error("wrong UA")
		}
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte("User-agent: *\nDisallow: /private\n"))
		case "/search.php":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<a class="search-result-card" href="hund.php?hid=1"><div class="search-result-name">Example Boxer</div></a><a class="search-result-card" href="hund.php?hid=99"><div class="search-result-name">Unrelated dog</div></a>`))
		case "/hund.php":
			if r.URL.Query().Get("hid") != "1" {
				t.Error("unrelated page fetched")
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(boxerenFixture))
		default:
			t.Error("unexpected request")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	s := &PublicRegistry{Info: registryDirectory[0], Origin: server.URL, Client: newConnector("", "").Client, Gate: &sourceGate{Pacing: sourcePacing{time.Millisecond, time.Millisecond}}}
	children := map[string][]Sourced{}
	found, e := s.lookup(context.Background(), Dog{Name: "Example Boxer"}, nil, children)
	if e != nil || len(found) != 1 || len(children["1"]) != 1 || strings.Join(paths, ",") != "/robots.txt,/search.php,/hund.php" {
		t.Fatalf("found %v children %v paths %v err %v", found, children, paths, e)
	}
	if _, e = s.get(context.Background(), "/private", nil); e == nil || len(paths) != 3 {
		t.Fatal("robots denial ignored")
	}
	if _, e = s.lookup(context.Background(), Dog{Name: "Example Boxer"}, map[string]map[string]bool{"boxeren": {"1": true}}, nil); e != nil || len(paths) != 4 {
		t.Fatalf("known source id did not avoid search %v %v", paths, e)
	}
}

func TestPublicRegistryConfig(t *testing.T) {
	t.Setenv("PEDIGREE_ONLINE_AUTHORISED", "false")
	t.Setenv("BREED_ARCHIVE_AUTHORISED","false")
	settings, infos, e := configureRegistries(nil, sourcePacing{}, "boxeren,boxer-klubben,dutch-dog-data,boxeren")
	if e != nil || len(settings) != 3 || !infos[0].Enabled || !infos[1].Enabled || !infos[2].Enabled || settings[0].Gate.ID == settings[1].Gate.ID || settings[2].Gate.ID != 4 {
		t.Fatalf("unexpected config %v %v %v", settings, infos, e)
	}
	if _, _, e = configureRegistries(nil, sourcePacing{}, "breed-archive"); e == nil {
		t.Fatal("restricted source enabled")
	}
	if _, _, e = configureRegistries(nil, sourcePacing{}, "pedigree-online"); e == nil || !strings.Contains(e.Error(), "automated retrieval") {
		t.Fatal("Pedigree Online access restriction not reported")
	}
	found := false
	for _, info := range infos {
		if info.ID == "pedigree-online" {
			found = true
			if info.Enabled || info.TermsURL != "https://dogs.pedigreeonline.com/terms" {
				t.Fatal("incorrect Pedigree Online metadata")
			}
		}
	}
	if !found {
		t.Fatal("missing Pedigree Online directory entry")
	}
}

func TestPublicRegistryWorkerIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte("User-agent: *\n"))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/search.php":
			w.Write([]byte(`<a class="search-result-card" href="hund.php?hid=1"><div class="search-result-name">Example Boxer</div></a>`))
		case "/hund.php":
			if r.URL.Query().Get("hid") == "1" {
				w.Write([]byte(boxerenFixture))
				return
			}
			w.WriteHeader(404)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	registry := &PublicRegistry{Info: registryDirectory[0], Origin: server.URL, Client: newConnector("", "").Client, Gate: &sourceGate{DB: db, ID: 2, Pacing: sourcePacing{time.Millisecond, time.Millisecond}}}
	w := Worker{DB: db, Registries: []*PublicRegistry{registry}}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	tx, e := db.BeginTx(ctx, nil)
	must(e)
	id, e := resolve(ctx, tx, "", Ref{Name: "Example Boxer", Registry: "NHSB", Registration: "12345"}, 0)
	must(e)
	must(putRoot(ctx, tx, Root{DogID: id, Ancestors: true, AncestorLimit: 1, Offspring: true, OffspringLimit: 1, Enabled: true, RefreshHours: 168}))
	must(startRun(ctx, tx, id))
	must(tx.Commit())
	// The legacy adapter's cooldown does not affect a public registry.
	_, e = db.Exec("UPDATE source_request_gate SET next_request_at=now()+interval '1 hour' WHERE id=1")
	must(e)
	for i := 0; i < 15; i++ {
		j, e := w.claim(ctx)
		if e == sql.ErrNoRows {
			break
		}
		must(e)
		must(w.process(ctx, j))
	}
	var count int
	must(db.QueryRow("SELECT count(*) FROM dogs").Scan(&count))
	if count != 4 {
		t.Fatalf("expected root, two parents and one child; got %d", count)
	}
	d, e := dogByID(ctx, db, id)
	must(e)
	if d.SireID == nil || d.DamID == nil {
		t.Fatal("missing parent links")
	}
	must(db.QueryRow("SELECT count(*) FROM dogs WHERE sire_id=$1", id).Scan(&count))
	if count != 1 {
		t.Fatalf("expected one direct child, got %d", count)
	}
	loc, e := dogSourceLocations(ctx, db, id)
	must(e)
	if len(loc) == 0 {
		t.Fatal("missing registry link")
	}
}

// Verified public Afkom section links directly to individual dog profiles.
func TestClubOffspring(t *testing.T) {
	doc, err := html.Parse(strings.NewReader(`<h4>Far</h4><a href="grunddata.asp?hundID=99">Not offspring</a>
<h4>Afkom (Haleknæk / UF-blinkhinde / Krypto)</h4>
<a href="grunddata.asp?hundID=03222%2F93">Fixture Child</a>, 03222/93<br>
<a href="grunddata.asp?hundID=03222%2F93">Fixture Child</a><br>
<a href="grunddata.asp?hundID=LOE123">Fixture Foreign Child</a><br>
<a href="https://example.com/grunddata.asp?hundID=91">Unrelated</a>
<h4>Ejer</h4><a href="grunddata.asp?hundID=92">Unrelated</a>`))
	if err != nil { t.Fatal(err) }
	parent := Record{Ref: Ref{ID: "26128/90", Name: "Fixture Parent", Sex: "M"}}
	children, err := clubOffspring(doc, parent, "https://www.boxer-klubben.dk")
	if err != nil || len(children) != 2 { t.Fatalf("offspring: %+v; %v", children, err) }
	if c := children[0].Record; c.ID != "03222/93" || c.Sire == nil || *c.Sire != parent.Ref || c.URL != "https://www.boxer-klubben.dk/boxer/avlsdatabase/grunddata.asp?hundID=03222%2F93" { t.Fatalf("incorrect offspring: %+v", c) }
	if c := children[1].Record; c.Registry != "LOE" || c.Registration != "123" { t.Fatalf("missing registration: %+v", c) }
	parent.Sex = "F"
	children, err = clubOffspring(doc, parent, "https://www.boxer-klubben.dk")
	if err != nil || children[0].Record.Dam == nil || children[0].Record.Sire != nil { t.Fatalf("missing dam: %+v %v", children, err) }
}

func TestBoxerenKennelAlias(t *testing.T) {
	d := Dog{Name: "Fixture Boxer V.D. Hof", DOB: "2012-11-27", Sex: "M", Registrations: []Ref{{Registry: "NHSB", Registration: "12345"}}}
	r := Ref{ID: "1983", Name: "Fixture Boxer van de Hof", DOB: "2012-11-27", Sex: "M"}
	if !matches(d, r, "boxeren", nil) || matches(d, r, "other", nil) { t.Fatal("source-specific alias not recognised") }
	r.DOB = ""
	if matches(d, r, "boxeren", nil) { t.Fatal("name-only alias accepted") }
	r.DOB = d.DOB
	r.Registry, r.Registration = "NHSB", "54321"
	if matches(d, r, "boxeren", nil) { t.Fatal("conflicting registration accepted") }
}

// The first two registries need data found at the last registry. Ensure the
// same indexing run revisits both, combines all three lists and deduplicates
// the shared child without requiring a manual refresh.
func TestMultiRegistryOffspringIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	name := "Example Boxer v.d. Testhof"
	expanded := "Example Boxer van de Testhof"
	boxeren := strings.ReplaceAll(boxerenFixture, "Example Boxer", expanded)
	boxeren = strings.Replace(boxeren, "</tbody></table></details>", `<tr><td>12.01.2024</td><td><a href="hund.php?hid=6">Boxeren Only Child</a></td><td>Brindle</td><td>Female</td></tr></tbody></table></details>`, 1)
	boxeren = strings.Replace(boxeren, "1 offspring registered", "2 offspring registered", 1)
	dutch := strings.ReplaceAll(dutchFixtureWithIDs(), "Example Boxer", name)
	club := `<h3><b>`+name+`<br></b></h3><h4>Far</h4><b>Ingen oplysninger</b><h4>Mor</h4><b>Ingen oplysninger</b>
<h4>Afkom (Haleknæk / UF-blinkhinde / Krypto)</h4><a href="grunddata.asp?hundID=LOE999">Danish Only Child</a>, LOE999
<h4>Stambogsnummer</h4><b>NHSB12345</b><h4>Født</h4><b>10-02-2020</b><h4>Køn</h4><b>Han</b><h4>Farve</h4><b>Fawn</b>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" { w.Header().Set("Content-Type","text/plain"); w.Write([]byte("User-agent: *\n")); return }
		w.Header().Set("Content-Type","text/html")
		switch r.URL.Path {
		case "/search.php":
			if r.URL.Query().Get("name") == expanded {
				w.Write([]byte(`<a class="search-result-card" href="hund.php?hid=1"><span class="search-result-name">`+expanded+`</span></a>`))
			} else {
				// A recognised empty result is a real HTML response, not an
				// empty HTTP body (which is an interrupted/unreadable page).
				w.Write([]byte(`<html><body>No matching dogs</body></html>`))
			}
		case "/hund.php": w.Write([]byte(boxeren))
		case dutchDetails+"1": w.Write([]byte(dutch))
		case "/boxer/avlsdatabase/grunddata.asp":
			if r.URL.Query().Get("hundID") == "NHSB12345" { w.Write([]byte(club)); return }
			w.WriteHeader(404)
		default: w.WriteHeader(404)
		}
	}))
	defer server.Close()
	makeRegistry := func(i, gate int) *PublicRegistry {
		return &PublicRegistry{Info: registryDirectory[i], Origin: server.URL, Client: newConnector("", "").Client, Gate: &sourceGate{DB:db, ID:gate, Pacing:sourcePacing{time.Millisecond,time.Millisecond}}}
	}
	dutchRegistry := makeRegistry(2, 4)
	dutchRegistry.dutchSearchPage = func(_ context.Context, q string) (*html.Node, error) {
		if q == name { return dutchSearchFixture(strings.ReplaceAll(dutchRootRow, "Example Boxer", name), 1), nil }
		return dutchSearchFixture("", 0), nil
	}
	w := Worker{DB:db, Registries:[]*PublicRegistry{makeRegistry(0,2),makeRegistry(1,3),dutchRegistry}}
	must := func(err error) { t.Helper(); if err != nil { t.Fatal(err) } }
	tx, err := db.BeginTx(ctx,nil); must(err)
	id, err := resolve(ctx,tx,"",Ref{Name:name},0); must(err)
	must(putRoot(ctx,tx,Root{DogID:id,Offspring:true,OffspringLimit:1,Enabled:true,RefreshHours:168}))
	must(startRun(ctx,tx,id)); must(tx.Commit())
	// A paused optional API must not block any independent public provider.
	w.Connector = newConnector(server.URL, "")
	w.Connector.Gate = &sourceGate{DB:db,ID:1,Pacing:sourcePacing{time.Millisecond,time.Millisecond}}
	_, err = db.Exec("UPDATE source_request_gate SET next_request_at=now()+interval '1 hour' WHERE id=1"); must(err)
	j, err := w.claim(ctx); must(err); must(w.process(ctx,j))
	var note string
	must(db.QueryRow("SELECT error FROM jobs WHERE id=$1",j.ID).Scan(&note))
	var count int
	must(db.QueryRow("SELECT count(*) FROM dogs WHERE sire_id=$1",id).Scan(&count))
	if count != 3 { t.Fatalf("expected 3 unique offspring from 3 sources, got %d: %s",count,note) }
	must(db.QueryRow("SELECT count(DISTINCT source) FROM observations WHERE dog_id=$1",id).Scan(&count))
	if count != 3 { t.Fatalf("expected all 3 root sources, got %d",count) }
	must(db.QueryRow("SELECT count(DISTINCT o.source) FROM observations o JOIN dogs d ON d.id=o.dog_id WHERE d.name='Example Child' AND d.sire_id=$1",id).Scan(&count))
	if count != 2 { t.Fatalf("shared child should have two sources, got %d",count) }
	if !strings.Contains(note,"4 offspring candidates; 3 linked offspring") { t.Fatalf("unexpected result: %s",note) }
}
