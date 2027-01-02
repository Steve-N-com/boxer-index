package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

type Ref struct {
	ID           string `json:"id,omitempty"`
	Name         string `json:"name"`
	Registry     string `json:"registry,omitempty"`
	Registration string `json:"registration,omitempty"`
	DOB          string `json:"dob,omitempty"`
	Sex          string `json:"sex,omitempty"`
}
type Record struct {
	Ref
	Colour string `json:"colour,omitempty"`
	Sire   *Ref   `json:"sire,omitempty"`
	Dam    *Ref   `json:"dam,omitempty"`
	URL    string `json:"url,omitempty"`
}
type Dog struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	DOB           string `json:"dob"`
	Sex           string `json:"sex"`
	Colour        string `json:"colour"`
	SireID        *int64 `json:"sire_id"`
	DamID         *int64 `json:"dam_id"`
	Registrations []Ref  `json:"registrations"`
}
type Root struct {
	DogID              int64     `json:"dog_id"`
	Ancestors          bool      `json:"ancestors"`
	AncestorLimit      int       `json:"ancestor_limit"`
	MissingAncestorsOnly bool     `json:"missing_ancestors_only"`
	Offspring          bool      `json:"offspring"`
	OffspringLimit     int       `json:"offspring_limit"`
	OffspringAncestors bool      `json:"offspring_ancestors"`
	Enabled            bool      `json:"enabled"`
	RefreshHours       int       `json:"refresh_hours"`
	Run                int64     `json:"run"`
	NextRun            time.Time `json:"next_run"`
	Name               string    `json:"name"`
}
type Job struct {
	ID        int64  `json:"id"`
	RootID    int64  `json:"root_id"`
	RootName  string `json:"root_name"`
	Run       int64  `json:"run"`
	DogID     int64  `json:"dog_id"`
	Direction string `json:"direction"`
	Depth     int    `json:"depth"`
	State     string `json:"state"`
	Attempts  int    `json:"attempts"`
	Error     string `json:"error"`
	Name      string `json:"name"`
}

func normalize(s string) string {
	// Only drop case, punctuation and spaces: retain non-ASCII letters.
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}
func registrationKey(r Ref) string {
	a, b := normalize(r.Registry), normalize(r.Registration)
	if a == "" || b == "" {
		return ""
	}
	return a + ":" + b
}
func refKey(r *Ref) string {
	if r == nil {
		return ""
	}
	if k := registrationKey(*r); k != "" {
		return "r:" + k
	}
	if r.ID != "" {
		return "i:" + r.ID
	}
	if normalize(r.Name) != "" {
		return "n:" + normalize(r.Name)
	}
	return ""
}
func validRef(r Ref) error {
	if normalize(r.Name) == "" {
		return errors.New("dog name is required")
	}
	if len(r.Name) > 300 || len(r.ID) > 300 || len(r.Registry) > 100 || len(r.Registration) > 100 {
		return errors.New("field too long")
	}
	if (r.Registry == "") != (r.Registration == "") {
		return errors.New("registry and registration must be supplied together")
	}
	if r.DOB != "" {
		if _, e := time.Parse("2006-01-02", r.DOB); e != nil {
			return errors.New("dob must be YYYY-MM-DD")
		}
	}
	if r.Sex != "" && r.Sex != "M" && r.Sex != "F" {
		return errors.New("sex must be M, F or empty")
	}
	return nil
}
func validateRecord(r Record) error {
	if r.ID == "" {
		return errors.New("stable source id is required")
	}
	if e := validRef(r.Ref); e != nil {
		return e
	}
	for _, p := range []*Ref{r.Sire, r.Dam} {
		if p != nil {
			if e := validRef(*p); e != nil {
				return fmt.Errorf("parent: %w", e)
			}
		}
	}
	if r.Sire != nil && r.Sire.Sex == "F" || r.Dam != nil && r.Dam.Sex == "M" {
		return errors.New("parent sex contradicts role")
	}
	if len(r.Colour) > 150 || len(r.URL) > 1000 {
		return errors.New("field too long")
	}
	return nil
}
func compatible(a Dog, b Ref) bool {
	return (a.Sex == "" || b.Sex == "" || a.Sex == b.Sex) && (a.DOB == "" || b.DOB == "" || a.DOB == b.DOB)
}
func identityMatch(a Dog, b Ref) bool {
	if !compatible(a, b) {
		return false
	}
	for _, r := range a.Registrations {
		if k := registrationKey(r); k != "" && k == registrationKey(b) {
			return true
		}
	}
	return normalize(a.Name) == normalize(b.Name) && a.DOB != "" && a.DOB == b.DOB
}
func depthAllowed(depth, limit int) bool { return limit == 0 || depth < limit }
func jsonBytes(v any) []byte             { b, _ := json.Marshal(v); return b }
