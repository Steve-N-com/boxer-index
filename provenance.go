package main

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path"
	"strings"
	"unicode"
)

// SourceLocation is evidence for a canonical dog, not an identity key.
// Relation distinguishes a direct source record from a parent mentioned in it.
type SourceLocation struct {
	Source   string `json:"source"`
	SourceID string `json:"source_id"`
	Kind     string `json:"kind"`
	Relation string `json:"relation"`
	Location string `json:"location"`
}

// Source files are uploaded by value; never retain a client filesystem path.
func sourceFilename(name string) (string, error) {
	if name == "" {
		return "", nil // compatible with older import clients
	}
	name = path.Base(strings.ReplaceAll(name, `\`, `/`))
	if name == "." || name == ".." || name == "/" || len(name) > 255 || strings.TrimSpace(name) == "" || strings.ContainsFunc(name, unicode.IsControl) {
		return "", errors.New("invalid source filename")
	}
	return name, nil
}

// Only absolute HTTP(S) addresses without embedded credentials are links.
// Reject whitespace/control characters and backslashes to avoid parser ambiguity.
func safeSourceURL(raw string) string {
	if raw == "" || len(raw) > 1000 || strings.Contains(raw, `\`) || strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return ""
	}
	normalized := u.String()
	if len(normalized) > 1000 {
		return ""
	}
	return normalized
}

func saveSourceLocations(ctx context.Context, tx *sql.Tx, dogID int64, s Sourced, relation string) error {
	add := func(kind, location string) error {
		if location == "" {
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO source_locations(dog_id,source,source_id,kind,relation,location) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, dogID, s.Source, s.Record.ID, kind, relation, location)
		return err
	}
	for _, filename := range s.Filenames {
		if err := add("file", filename); err != nil {
			return err
		}
	}
	if link := safeSourceURL(s.Record.URL); link != "" {
		return add("url", link)
	}
	return add("lookup", safeSourceURL(s.LookupURL))
}

func dogSourceLocations(ctx context.Context, q querier, dogID int64) ([]SourceLocation, error) {
	rows, err := q.QueryContext(ctx, `SELECT source,source_id,kind,relation,location FROM source_locations WHERE dog_id=$1 ORDER BY source,source_id,relation,kind,location`, dogID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	locations := []SourceLocation{}
	for rows.Next() {
		var loc SourceLocation
		if err = rows.Scan(&loc.Source, &loc.SourceID, &loc.Kind, &loc.Relation, &loc.Location); err != nil {
			return nil, err
		}
		if loc.Kind != "file" {
			loc.Location = safeSourceURL(loc.Location)
			if loc.Location == "" {
				continue
			}
		}
		locations = append(locations, loc)
	}
	return locations, rows.Err()
}
