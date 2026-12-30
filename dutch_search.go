package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// Search results contain ordinary table rows with the detail page ID in the
// row's id attribute. Never treat a registration number as a profile ID.
var dutchSearchCount = regexp.MustCompile(`(?i)^[0-9.]+ tot ([0-9.]+) van ([0-9.]+) resultaten$`)

func dutchSearchCandidates(doc *html.Node, dog Dog, registrationOnly bool) (map[string]Ref, error) {
	table := elementID(doc, "tblResults")
	info := elementID(doc, "tblResults_info")
	if table == nil || info == nil {
		return nil, errors.New("Dutch Dog Data search results not recognised")
	}
	// The live site deliberately leaves the result-count field empty
	// when its DataTables empty-result row is displayed.
	if nodeText(info) == "" {
		empty := class(table, "dataTables_empty")
		if empty != nil && attr(empty, "colspan") == "5" && strings.HasPrefix(nodeText(empty), "Geen resultaten om weer te geven") {
			return map[string]Ref{}, nil
		}
		return nil, errors.New("Dutch Dog Data empty result state not recognised")
	}
	count := dutchSearchCount.FindStringSubmatch(nodeText(info))
	if len(count) != 3 {
		return nil, errors.New("Dutch Dog Data result count not recognised")
	}
	end, e1 := strconv.Atoi(strings.ReplaceAll(count[1], ".", ""))
	total, e2 := strconv.Atoi(strings.ReplaceAll(count[2], ".", ""))
	if e1 != nil || e2 != nil || end != total || total > 1000 {
		return nil, errors.New("Dutch Dog Data search returned multiple pages; refine the name or registration")
	}
	expected := []string{"Stamboeknr.", "Naam", "Geslacht", "Geboortedatum", "Ras"}
	headers := nodes(table, func(n *html.Node) bool { return n.Data == "th" })
	if len(headers) != len(expected) {
		return nil, errors.New("Dutch Dog Data search columns changed")
	}
	for i, h := range headers {
		if nodeText(h) != expected[i] {
			return nil, errors.New("Dutch Dog Data search columns changed")
		}
	}
	strong, weak := map[string]Ref{}, map[string]Ref{}
	rows := 0
	for _, row := range nodes(table, func(n *html.Node) bool { return n.Data == "tr" }) {
		cells := nodes(row, func(n *html.Node) bool { return n.Data == "td" })
		if len(cells) == 0 || len(cells) == 1 && attr(cells[0], "colspan") == "5" && total == 0 {
			continue
		}
		if len(cells) != 5 {
			return nil, errors.New("Dutch Dog Data search rows changed")
		}
		rows++
		id := attr(row, "id")
		if !numericID.MatchString(id) || !dutchBoxer(nodeText(cells[4])) {
			continue
		}
		ref := Ref{ID: id, Name: nodeText(cells[1]), Sex: registrySex(nodeText(cells[2])), DOB: registryDate(nodeText(cells[3]))}
		dutchRegistration(&ref, nodeText(cells[0]))
		if validRef(ref) != nil || ref.Registration == "" || !compatible(dog, ref) {
			continue
		}
		exact, conflict := false, false
		for _, reg := range dog.Registrations {
			if registrationKey(reg) == registrationKey(ref) {
				exact = true
			}
			if normalize(reg.Registry) == normalize(ref.Registry) && reg.NumberDifferent(ref) {
				conflict = true
			}
		}
		if conflict {
			continue
		}
		if exact || !registrationOnly && identityMatch(dog, ref) {
			strong[id] = ref
		} else if !registrationOnly && normalize(ref.Name) == normalize(dog.Name) {
			weak[id] = ref
		}
	}
	if rows != total {
		return nil, errors.New("Dutch Dog Data search results incomplete")
	}
	if len(strong) > 0 {
		if len(strong) > 2 {
			return nil, errors.New("multiple exact Dutch Dog Data registrations; review identity")
		}
		return strong, nil
	}
	if len(weak) > 1 {
		return nil, errors.New("ambiguous Dutch Dog Data name; supply registration or birth date")
	}
	return weak, nil
}

type dutchQuery struct {
	value        string
	registration bool
}

func dutchQueries(d Dog) []dutchQuery {
	var queries []dutchQuery
	// The public search box accepts a bare NHSB number, not a profile ID.
	for _, reg := range d.Registrations {
		if normalize(reg.Registry) == "nhsb" && numericID.MatchString(strings.TrimSpace(reg.Registration)) {
			queries = append(queries, dutchQuery{strings.TrimSpace(reg.Registration), true})
			break
		}
	}
	// Other registry numbers are searched with their prefix to avoid matching
	// a different national register's identically numbered dog.
	if len(queries) == 0 {
		for _, reg := range d.Registrations {
			value := strings.TrimSpace(strings.ToUpper(reg.Registry) + " " + reg.Registration)
			if registrationKey(reg) != "" && len(value) <= 100 {
				queries = append(queries, dutchQuery{value, true})
				break
			}
		}
	}
	if name := strings.TrimSpace(d.Name); len(name) >= 2 && len(name) <= 300 {
		queries = append(queries, dutchQuery{name, false})
	}
	return queries
}

func (s *PublicRegistry) dutchSearch(ctx context.Context, d Dog) (map[string]Ref, error) {
	queries := dutchQueries(d)
	if len(queries) == 0 {
		return nil, nil
	}
	// Tests substitute a rendered HTML fixture for the real browser only; the
	// same result parser and candidate checks run in production.
	if s.dutchSearchPage != nil {
		for _, q := range queries {
			doc, e := s.dutchSearchPage(ctx, q.value)
			if e != nil {
				return nil, e
			}
			found, e := dutchSearchCandidates(doc, d, q.registration)
			if e != nil || len(found) > 0 {
				return found, e
			}
		}
		return nil, nil
	}
	if e := s.ensureRobots(ctx); e != nil {
		return nil, e
	}
	if !s.robotsAllows("/") || !s.robotsAllows("/Home/Search") {
		return nil, errors.New("robots.txt disallows Dutch Dog Data search")
	}
	browser, e := newDutchBrowser(ctx, s)
	if e != nil {
		return nil, e
	}
	defer browser.close()
	// Use the ordinary public search form; no undocumented API, guessed
	// endpoint, login, CAPTCHA handling, user-agent rotation or stealth.
	if e = s.browserActionNamed(ctx, "open-search", browser.open); e != nil {
		return nil, e
	}
	for _, q := range queries {
		var doc *html.Node
		e = s.browserActionNamed(ctx, searchAction(q.registration), func(c context.Context) error {
			var err error
			doc, err = browser.search(c, q.value)
			return err
		})
		if e != nil {
			return nil, e
		}
		found, e := dutchSearchCandidates(doc, d, q.registration)
		if e != nil || len(found) > 0 {
			return found, e
		}
	}
	return nil, nil
}

func verifyDutchSearchResult(expected Ref, actual Record) error {
	if expected.ID != actual.ID || registrationKey(expected) != registrationKey(actual.Ref) || normalize(expected.Name) != normalize(actual.Name) || expected.DOB != "" && actual.DOB != "" && expected.DOB != actual.DOB || expected.Sex != "" && actual.Sex != "" && expected.Sex != actual.Sex {
		return fmt.Errorf("Dutch Dog Data search result and profile disagree")
	}
	return nil
}
