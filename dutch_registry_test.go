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

// Invented dogs and numbers, matching the inspected public HTML structure.
const dutchFixture = `<h1>Example Boxer</h1><table>
<tr><td>Stamboeknummer:</td><td>12345</td></tr>
<tr><td>Ras / Variëteit:</td><td>Boxer Geel</td></tr>
<tr><td>Geslacht:</td><td>Reu</td></tr>
<tr><td>Geboortedatum:</td><td>10-02-2020</td></tr>
<tr><td>Kleur:</td><td>GEEL</td></tr>
<tr><td>Naam vader:</td><td><a href="/Home/Details/2">Example Sire</a></td></tr>
<tr><td>Stamboeknummer vader:</td><td>LOE 123</td></tr>
<tr><td>Ras / Variëteit vader:</td><td>Boxer Geel</td></tr>
<tr><td>Naam moeder:</td><td><a href="/Home/Details/3">Example Dam</a></td></tr>
<tr><td>Stamboeknummer moeder:</td><td>23456</td></tr>
<tr><td>Ras / Variëteit moeder:</td><td>Boxer Gestroomd</td></tr>
<tr><td>Eigenaar:</td><td>Personal information</td></tr></table>
<table id="tblNakomelingen"><thead><tr><th>Naam</th><th>Stamboeknummer</th><th>Geboortedatum</th><th>Ras / Variëteit</th><th>Kleur</th><th>Geslacht</th></tr></thead><tbody>
<tr><td>Example Child</td><td>34567</td><td>12-01-2024</td><td>Boxer Geel</td><td>GEEL</td><td>Teef</td></tr>
<tr><td>Unrelated breed</td><td>44444</td><td>12-01-2024</td><td>Beagle</td><td>GEEL</td><td>Reu</td></tr>
</tbody></table><a href="/Home/Details/99">Unrelated dog</a>`

func TestDutchProfileURL(t *testing.T) {
	for _, u := range []string{"https://www.dutchdogdata.nl/Home/Details/123", "https://dutchdogdata.nl/Home/Details/123"} {
		if dutchProfileID(u, false) != "123" {
			t.Errorf("rejected %s", u)
		}
	}
	for _, u := range []string{"http://www.dutchdogdata.nl/Home/Details/123", "https://www.dutchdogdata.nl.evil.example/Home/Details/123", "https://evil.example/Home/Details/123", "https://www.dutchdogdata.nl:123/Home/Details/123", "https://user@www.dutchdogdata.nl/Home/Details/123", "https://www.dutchdogdata.nl/Home/Details/abc", "https://www.dutchdogdata.nl/Home/Details/123?x=1", "/Home/Details/123", "//www.dutchdogdata.nl/Home/Details/123"} {
		if dutchProfileID(u, false) != "" {
			t.Errorf("accepted %s", u)
		}
	}
}
func TestDutchProfile(t *testing.T) {
	doc, err := html.Parse(strings.NewReader(dutchFixture))
	if err != nil {
		t.Fatal(err)
	}
	r, c, err := dutchProfile(doc, "1", dutchOrigin, true)
	if err != nil || r.Name != "Example Boxer" || r.Registry != "NHSB" || r.Registration != "12345" || r.DOB != "2020-02-10" || r.Sex != "M" || r.Sire == nil || r.Sire.ID != "2" || r.Sire.Registry != "LOE" || r.Dam == nil || r.Dam.ID != "3" || len(c) != 1 {
		t.Fatalf("profile %+v children %+v err %v", r, c, err)
	}
	child := c[0].Record
	if child.ID != "registration:nhsb:34567" || child.Sire == nil || child.Sire.ID != "1" || child.Sex != "F" || child.URL != dutchOrigin+dutchDetails+"1#nav-Nakomelingen" {
		t.Fatalf("child %+v", child)
	}
	if strings.Contains(string(jsonBytes(r)), "Personal information") {
		t.Fatal("personal data retained")
	}
	if _, c, err = dutchProfile(doc, "1", dutchOrigin, false); err != nil || len(c) != 0 {
		t.Fatal("offspring parsed without selection")
	}
	other, _ := html.Parse(strings.NewReader(strings.Replace(dutchFixture, "Boxer Geel", "Beagle", 1)))
	if _, _, err = dutchProfile(other, "1", dutchOrigin, false); err == nil {
		t.Fatal("accepted non-Boxer profile")
	}
}
func TestDutchWorkerIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte("User-agent: *\n"))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == dutchDetails+"1" {
			w.Write([]byte(dutchFixture))
			return
		}
		if r.URL.Path == dutchDetails+"2" || r.URL.Path == dutchDetails+"3" {
			w.WriteHeader(404)
			return
		}
		t.Errorf("unexpected path %s", r.URL.Path)
		w.WriteHeader(404)
	}))
	defer server.Close()
	registry := &PublicRegistry{Info: registryDirectory[2], Origin: server.URL, Client: newConnector("", "").Client, Gate: &sourceGate{DB: db, ID: 4, Pacing: sourcePacing{time.Millisecond, time.Millisecond}}}
	registry.dutchSearchPage = func(context.Context, string) (*html.Node, error) { return dutchSearchFixture("", 0), nil }
	w := Worker{DB: db, Registries: []*PublicRegistry{registry}}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	must(err)
	id, err := resolve(ctx, tx, "", Ref{Name: "Example Boxer"}, 0)
	must(err)
	child, err := resolve(ctx, tx, "local", Ref{ID: "child", Name: "Example Child", Registry: "NHSB", Registration: "34567"}, 0)
	must(err)
	_, err = tx.Exec("INSERT INTO registry_seeds(dog_id,source,source_id) VALUES($1,$2,'1')", id, dutchSource)
	must(err)
	must(putRoot(ctx, tx, Root{DogID: id, Ancestors: true, AncestorLimit: 1, Offspring: true, OffspringLimit: 1, Enabled: true, RefreshHours: 168}))
	must(startRun(ctx, tx, id))
	must(tx.Commit())
	for i := 0; i < 15; i++ {
		j, err := w.claim(ctx)
		if err == sql.ErrNoRows {
			break
		}
		must(err)
		must(w.process(ctx, j))
	}
	var count int
	must(db.QueryRow("SELECT count(*) FROM dogs").Scan(&count))
	if count != 4 {
		t.Fatalf("expected 4 deduplicated dogs, got %d", count)
	}
	d, err := dogByID(ctx, db, id)
	must(err)
	if d.SireID == nil || d.DamID == nil {
		t.Fatal("missing parent links")
	}
	c, err := dogByID(ctx, db, child)
	must(err)
	if c.SireID == nil || *c.SireID != id {
		t.Fatal("missing offspring link")
	}
	var location string
	must(db.QueryRow("SELECT location FROM source_locations WHERE dog_id=$1 AND source=$2 AND kind='url'", child, dutchSource).Scan(&location))
	if location != server.URL+dutchDetails+"1#nav-Nakomelingen" {
		t.Fatalf("wrong evidence URL: %s", location)
	}
	ids := map[string]map[string]bool{}
	if _, err = registry.lookup(ctx, Dog{ID: id, Name: "Wrong Boxer"}, ids, nil); err == nil || len(ids) != 0 {
		t.Fatal("unverified seed accepted")
	}
	if !strings.Contains(strings.Join(paths, ","), dutchDetails+"2") || !strings.Contains(strings.Join(paths, ","), dutchDetails+"3") {
		t.Fatalf("missing linked ancestor requests %v", paths)
	}
}
