package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

const singleCatalogueDog = `{
  "dam": {
    "id": "849042",
    "sex": "F",
    "name": "ARIVKA V. BREDINGA",
    "registry": "NHSB",
    "registration": "1051050"
  },
  "dob": "1985-08-15",
  "sex": "M",
  "name": "IWAN V. BREDINGA",
  "sire": {
    "id": "849755",
    "sex": "M",
    "name": "MACHO V.D. KLAPPEHEIDE",
    "registry": "NHSB",
    "registration": "1329058"
  },
  "colour": "GESTROOMD MET WITTE AFT."
}`

func TestCatalogueJSONSingleAndArray(t *testing.T) {
	var id string
	for _, data := range []string{singleCatalogueDog, "[" + singleCatalogueDog + "]", "\ufeff \n" + singleCatalogueDog} {
		records, err := parseCatalogueJSON(data)
		if err != nil || len(records) != 1 {
			t.Fatalf("parse: %+v %v", records, err)
		}
		generated, err := prepareCatalogueRecords(records)
		if err != nil || generated != 1 {
			t.Fatalf("prepare: %d %v", generated, err)
		}
		rec := records[0]
		if !strings.HasPrefix(rec.ID, "local-v1-") || rec.Name != "IWAN V. BREDINGA" || rec.DOB != "1985-08-15" || rec.Registration != "" || rec.Sire.ID != "849755" || rec.Dam.ID != "849042" {
			t.Fatalf("unexpected record: %+v", rec)
		}
		if id == "" {
			id = rec.ID
		} else if rec.ID != id {
			t.Fatal("ID changed depending on JSON representation")
		}
	}
	records, err := parseCatalogueJSON(`[{"name":"Boxer A","id":"official-1"},{"name":"Boxer B","sire":{"name":"Known sire"}}]`)
	if err != nil {
		t.Fatal(err)
	}
	generated, err := prepareCatalogueRecords(records)
	if err != nil || generated != 1 || records[0].ID != "official-1" || records[1].ID == "" || records[1].Sire.ID != "" {
		t.Fatalf("explicit and missing IDs: %+v %d %v", records, generated, err)
	}
}

func TestCatalogueGeneratedIdentity(t *testing.T) {
	a := Record{Ref: Ref{Name: "MILO", Registry: "NHSB", Registration: "123-45", DOB: "2020-01-01"}}
	b := Record{Ref: Ref{Name: "Milo updated", Registry: "nhsb", Registration: "12345"}, Colour: "Brindle"}
	if catalogueLocalID(a) != catalogueLocalID(b) {
		t.Fatal("normalized registration should dominate")
	}
	b.Registration = "12346"
	if catalogueLocalID(a) == catalogueLocalID(b) {
		t.Fatal("different registration numbers must not share an ID")
	}
	a.Registry, a.Registration = "", ""
	b = Record{Ref: Ref{Name: "Milo", DOB: "2020-01-01"}, Colour: "Fawn"}
	if catalogueLocalID(a) != catalogueLocalID(b) {
		t.Fatal("name and date key changed with case or nonidentity fields")
	}
	b.DOB = "2021-01-01"
	if catalogueLocalID(a) == catalogueLocalID(b) {
		t.Fatal("same name with a different date must not share an ID")
	}
	a.DOB = ""
	b = a
	b.Sire = &Ref{Name: "Another sire"}
	if catalogueLocalID(a) == catalogueLocalID(b) {
		t.Fatal("sparse records with different facts must not share an ID")
	}
	if catalogueLocalID(b) != catalogueLocalID(b) {
		t.Fatal("sparse record ID not deterministic")
	}
}

func TestCatalogueJSONValidationErrors(t *testing.T) {
	for _, tc := range []struct{ data, want string }{
		{"", "empty"},
		{"null", "one dog object"},
		{"[]", "1–50000"},
		{`[null]`, "Record 1: expected a dog object"},
		{`[{"name":"First"},42]`, "Record 2: expected a dog object"},
		{`[{"name":"First"},{"name":"Second","id":123}]`, "Record 2: Field \"id\" must be text"},
		{`{"name":"Dog","dam":{"name":"Dam","registration":123}}`, "registration"},
		{`{"name":"Dog",}`, "Invalid JSON near line"},
		{`{"name":"Dog"}{"name":"Other"}`, "Invalid JSON"},
		{`{"dogs":[{"name":"Dog"}]}`, "dog name is required"},
		{`{"name":"Dog","dob":"15-08-1985"}`, "dob must be YYYY-MM-DD"},
		{`{"name":"Dog","sire":{"name":"Father","registration":"123"}}`, "Record 1 (sire): registry and registration"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			// A malformed import must be rejected before attempting DB access.
			data := jsonBytes(map[string]string{"source": "local", "format": "json", "data": tc.data})
			w := httptest.NewRecorder()
			App{}.importFile(w, httptest.NewRequest("POST", "/api/import", strings.NewReader(string(data))))
			var response struct { Error string `json:"error"` }
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 400 || !strings.Contains(response.Error, tc.want) {
				t.Fatalf("HTTP %d: %s (%v)", w.Code, w.Body.String(), err)
			}
		})
	}
}

func TestCatalogueCSVWithoutID(t *testing.T) {
	csv := "name,dob,sex,sire_name\nIWAN V. BREDINGA,1985-08-15,M,MACHO V.D. KLAPPEHEIDE\n"
	for _, parser := range []func() ([]Record, error){
		func() ([]Record, error) { return parseCSV(strings.NewReader(csv)) },
		func() ([]Record, error) { return parseCediaCSV(csv) },
	} {
		records, err := parser()
		if err != nil || len(records) != 1 {
			t.Fatalf("CSV parse: %+v %v", records, err)
		}
		generated, err := prepareCatalogueRecords(records)
		if err != nil || generated != 1 || records[0].ID == "" || records[0].Sire.ID != "" {
			t.Fatalf("CSV prepare: %+v %d %v", records, generated, err)
		}
	}
}

func TestCatalogueImportSingleObjectReimport(t *testing.T) {
	db := testDB(t)
	a := App{DB: db}
	for _, tc := range []struct{ filename, data string }{
		{"iwan.json", singleCatalogueDog},
		{"iwan-again.json", "[" + singleCatalogueDog + "]"},
	} {
		req := httptest.NewRequest("POST", "/api/import", strings.NewReader(string(jsonBytes(map[string]string{
			"source": "local", "format": "json", "filename": tc.filename, "data": tc.data,
		}))))
		w := httptest.NewRecorder()
		a.importFile(w, req)
		var result struct {
			Count int `json:"count"`
			Generated int `json:"generated_ids"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.Count != 1 || result.Generated != 1 {
			t.Fatalf("import %d: %s (%v)", w.Code, w.Body.String(), err)
		}
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM catalogue WHERE source='local'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate catalogue rows: %d %v", count, err)
	}
	var raw []byte
	var filenames int
	if err := db.QueryRow("SELECT payload,cardinality(filenames) FROM catalogue WHERE source='local'").Scan(&raw, &filenames); err != nil || filenames != 2 {
		t.Fatalf("saved payload and filenames: %d %v", filenames, err)
	}
	var rec Record
	if err := json.Unmarshal(raw, &rec); err != nil || rec.Sire == nil || rec.Dam == nil || rec.Sire.ID != "849755" || rec.Dam.ID != "849042" || rec.Registration != "" {
		t.Fatalf("stored record: %+v %v", rec, err)
	}
}
