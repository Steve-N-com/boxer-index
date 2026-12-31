package main

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

const dutchSource = "dutch-dog-data"
const dutchOrigin = "https://www.dutchdogdata.nl"
const dutchDetails = "/Home/Details/"

// Only record links on the official origin are accepted. Relative links are
// permitted when reading that registry's own HTML, never for user input.
func dutchProfileID(raw string, relative bool) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || u.Opaque != "" {
		return ""
	}
	if u.Host == "" && u.Scheme == "" {
		if !relative {
			return ""
		}
	} else if u.Scheme != "https" || (!strings.EqualFold(u.Host, "www.dutchdogdata.nl") && !strings.EqualFold(u.Host, "dutchdogdata.nl")) {
		return ""
	}
	if !strings.HasPrefix(u.Path, dutchDetails) {
		return ""
	}
	id := strings.TrimPrefix(u.Path, dutchDetails)
	if !numericID.MatchString(id) {
		return ""
	}
	return id
}

func dutchSeed(ctx context.Context, q querier, dogID int64) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, "SELECT source_id FROM registry_seeds WHERE dog_id=$1 AND source=$2", dogID, dutchSource).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func dutchRegistration(r *Ref, value string) {
	value = strings.TrimSpace(value)
	if numericID.MatchString(value) {
		r.Registry, r.Registration = "NHSB", value
	} else {
		registration(r, value)
	}
}

func dutchBoxer(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	return value == "boxer" || strings.HasPrefix(value, "boxer ")
}

func dutchProfile(doc *html.Node, id, origin string, includeChildren bool) (Record, []Sourced, error) {
	fields := map[string]*html.Node{}
	for _, row := range nodes(doc, func(n *html.Node) bool { return n.Data == "tr" }) {
		cells := nodes(row, func(n *html.Node) bool { return n.Data == "td" })
		if len(cells) == 2 {
			fields[strings.TrimSuffix(nodeText(cells[0]), ":")] = cells[1]
		}
	}
	field := func(label string) string { return nodeText(fields[label]) }
	r := Record{Ref: Ref{ID: id, Name: nodeText(tag(doc, "h1")), DOB: registryDate(field("Geboortedatum")), Sex: registrySex(field("Geslacht"))}, Colour: field("Kleur"), URL: origin + dutchDetails + id}
	dutchRegistration(&r.Ref, field("Stamboeknummer"))
	if !dutchBoxer(field("Ras / Variëteit")) || r.Registration == "" || r.Sex == "" || !numericID.MatchString(id) {
		return r, nil, errors.New("Dutch Dog Data profile is not a recognised registered Boxer")
	}
	parent := func(role, sex string) *Ref {
		breed := field("Ras / Variëteit " + role)
		if breed != "" && !dutchBoxer(breed) {
			return nil
		}
		p := Ref{Name: field("Naam " + role), Sex: sex, ID: dutchProfileID(attr(tag(fields["Naam "+role], "a"), "href"), true)}
		dutchRegistration(&p, field("Stamboeknummer "+role))
		if (p.ID == "" && p.Registration == "") || validRef(p) != nil {
			return nil
		}
		return &p
	}
	r.Sire, r.Dam = parent("vader", "M"), parent("moeder", "F")
	if err := validateRecord(r); err != nil {
		return r, nil, err
	}
	if !includeChildren {
		return r, nil, nil
	}
	offspring, err := dutchOffspring(doc, r, origin)
	return r, offspring, err
}

// The detail page contains a hidden profile ID column in the server HTML.
// DataTables removes it from the visible table; accept both layouts and only
// read the dedicated offspring table (never siblings or other relatives).
func dutchOffspring(doc *html.Node, r Record, origin string) ([]Sourced, error) {
	table := elementID(doc, "tblNakomelingen")
	if table == nil {
		return nil, errors.New("Dutch Dog Data offspring table missing")
	}
	headers := nodes(table, func(n *html.Node) bool { return n.Data == "th" })
	expected := []string{"Naam", "Stamboeknummer", "Geboortedatum", "Ras / Variëteit", "Kleur", "Geslacht"}
	withID := len(headers) == len(expected)+1 && strings.EqualFold(nodeText(headers[0]), "Id")
	offset := 0
	if withID {
		offset = 1
	}
	if len(headers) != len(expected)+offset {
		return nil, errors.New("Dutch Dog Data offspring table changed")
	}
	for i, h := range headers[offset:] {
		if nodeText(h) != expected[i] {
			return nil, errors.New("Dutch Dog Data offspring columns changed")
		}
	}
	var children []Sourced
	seen := map[string]bool{}
	for _, row := range nodes(table, func(n *html.Node) bool { return n.Data == "tr" }) {
		cells := nodes(row, func(n *html.Node) bool { return n.Data == "td" })
		if len(cells) == 0 {
			continue
		}
		if len(cells) == 1 && (attr(cells[0], "colspan") == "6" || withID && attr(cells[0], "colspan") == "7") {
			continue
		}
		if len(cells) != len(headers) {
			return nil, errors.New("Dutch Dog Data offspring row changed")
		}
		profileID := ""
		if withID {
			profileID = nodeText(cells[0])
			cells = cells[1:]
		}
		if !dutchBoxer(nodeText(cells[3])) {
			continue
		}
		linkID := dutchProfileID(attr(tag(cells[0], "a"), "href"), true)
		if profileID != "" && (!numericID.MatchString(profileID) || linkID != "" && linkID != profileID) {
			return nil, errors.New("Dutch Dog Data offspring profile ID invalid or conflicting")
		}
		if profileID == "" {
			profileID = linkID
		}
		ref := Ref{Name: nodeText(cells[0]), DOB: registryDate(nodeText(cells[2])), Sex: registrySex(nodeText(cells[5])), ID: profileID}
		dutchRegistration(&ref, nodeText(cells[1]))
		location := r.URL + "#nav-Nakomelingen"
		if ref.ID != "" {
			location = origin + dutchDetails + ref.ID
		} else if key := registrationKey(ref); key != "" {
			// Registration-keyed evidence, NOT a guessed profile ID or URL.
			ref.ID = "registration:" + key
		} else {
			continue
		}
		if ref.ID == r.ID || registrationKey(ref) == registrationKey(r.Ref) || seen[ref.ID] {
			continue
		}
		seen[ref.ID] = true
		c := Record{Ref: ref, Colour: nodeText(cells[4]), URL: location}
		p := r.Ref
		if r.Sex == "M" {
			c.Sire = &p
		} else {
			c.Dam = &p
		}
		if err := validateRecord(c); err != nil {
			return nil, err
		}
		children = append(children, Sourced{Source: dutchSource, Record: c})
		if len(children) > 10000 {
			return nil, errors.New("Dutch Dog Data offspring limit exceeded")
		}
	}
	return children, nil
}

func (s *PublicRegistry) dutchLookup(ctx context.Context, d Dog, ids map[string]map[string]bool, children map[string][]Sourced) ([]Sourced, error) {
	candidates := map[string]bool{}
	for id := range ids[dutchSource] {
		if numericID.MatchString(id) {
			candidates[id] = true
		}
	}
	seed := ""
	if s.Gate.DB != nil {
		var err error
		seed, err = dutchSeed(ctx, s.Gate.DB, d.ID)
		if err != nil {
			return nil, err
		}
		if numericID.MatchString(seed) {
			candidates[seed] = true
		}
	}
	var searchResults map[string]Ref
	if len(candidates) == 0 {
		var err error
		searchResults, err = s.dutchSearch(ctx, d)
		if err != nil {
			return nil, err
		}
		for id := range searchResults {
			candidates[id] = true
		}
	}
	if len(candidates) > 2 {
		return nil, errors.New("multiple Dutch Dog Data profile IDs; review identity")
	}
	var found []Sourced
	for id := range candidates {
		doc, err := s.get(ctx, dutchDetails+id, nil)
		if err != nil {
			return found, err
		}
		if doc == nil {
			return found, errors.New("Dutch Dog Data profile not found")
		}
		r, _, err := dutchProfile(doc, id, s.Origin, false)
		if err != nil {
			return found, err
		}
		if expected, ok := searchResults[id]; ok {
			if err := verifyDutchSearchResult(expected, r); err != nil {
				return found, err
			}
		}
		if id == seed && !ids[dutchSource][id] {
			// User-selected link is only an identity anchor after verifying the record.
			if !compatible(d, r.Ref) || (normalize(d.Name) != normalize(r.Name) && !identityMatch(d, r.Ref)) {
				return found, errors.New("Dutch Dog Data seed does not match the selected dog")
			}
			for _, reg := range d.Registrations {
				if normalize(reg.Registry) == normalize(r.Registry) && reg.NumberDifferent(r.Ref) {
					return found, errors.New("Dutch Dog Data seed registration conflicts with selected dog")
				}
			}
			if ids != nil {
				if ids[dutchSource] == nil {
					ids[dutchSource] = map[string]bool{}
				}
				ids[dutchSource][id] = true
			}
		}
		found = append(found, Sourced{Source: dutchSource, Record: r})
		if children != nil {
			// A changed offspring table should not discard a verified parent.
			offspring, err := dutchOffspring(doc, r, s.Origin)
			if err != nil {
				return found, err
			}
			children[id] = offspring
		}
	}
	return found, nil
}
