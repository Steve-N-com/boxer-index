package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// parseCatalogueJSON accepts only a dog object or an array of dog objects.
// Decode the rows independently to explain field errors with the record number.
func parseCatalogueJSON(data string) ([]Record, error) {
	raw := bytes.TrimSpace(bytes.TrimPrefix([]byte(data), []byte("\ufeff")))
	if len(raw) == 0 {
		return nil, errors.New("The JSON file is empty. Include at least one dog record.")
	}
	var rows []json.RawMessage
	switch raw[0] {
	case '{':
		rows = []json.RawMessage{raw}
	case '[':
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, catalogueJSONError(raw, err)
		}
	default:
		return nil, errors.New("The JSON file must contain one dog object { ... } or an array of dog objects [ ... ].")
	}
	if len(rows) == 0 || len(rows) > 50000 {
		return nil, errors.New("Import requires 1–50000 dog records.")
	}
	records := make([]Record, 0, len(rows))
	for i, row := range rows {
		row = bytes.TrimSpace(row)
		if len(row) == 0 || row[0] != '{' {
			return nil, fmt.Errorf("Record %d: expected a dog object { ... }, not a null, array or scalar value.", i+1)
		}
		var record Record
		if err := json.Unmarshal(row, &record); err != nil {
			return nil, fmt.Errorf("Record %d: %w", i+1, catalogueJSONError(row, err))
		}
		records = append(records, record)
	}
	return records, nil
}

func catalogueJSONError(raw []byte, err error) error {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		offset := syntax.Offset - 1
		if offset < 0 {
			offset = 0
		}
		if offset > int64(len(raw)) {
			offset = int64(len(raw))
		}
		before := raw[:int(offset)]
		line := bytes.Count(before, []byte("\n")) + 1
		column := len(before) - bytes.LastIndexByte(before, '\n')
		return fmt.Errorf("Invalid JSON near line %d, column %d: %s. Check quotes, commas and brackets.", line, column, syntax.Error())
	}
	var field *json.UnmarshalTypeError
	if errors.As(err, &field) {
		name := field.Field
		if name == "" {
			name = "record"
		}
		switch field.Type.Kind() {
		case reflect.String:
			return fmt.Errorf("Field %q must be text (a JSON string). Put values such as IDs and registration numbers in quotes.", name)
		case reflect.Struct:
			return fmt.Errorf("Field %q must be an object { ... } or null.", name)
		default:
			return fmt.Errorf("Field %q has an invalid JSON value.", name)
		}
	}
	return fmt.Errorf("Unable to read JSON: %w", err)
}

// Local IDs are versioned, deterministic and scoped by the catalogue's source.
// Prefer the same strong identifiers the matching code already uses. Sparse
// records have no reliable identity key: fingerprint their complete supplied
// facts instead of treating all dogs with the same name as one dog.
func catalogueLocalID(rec Record) string {
	var key []byte
	switch {
	case registrationKey(rec.Ref) != "":
		key = jsonBytes([]string{"registration", registrationKey(rec.Ref)})
	case rec.DOB != "":
		key = jsonBytes([]string{"name-dob", normalize(rec.Name), rec.DOB})
	default:
		rec.ID = ""
		key = jsonBytes([]any{"record", rec})
	}
	return fmt.Sprintf("local-v1-%x", sha256.Sum256(key))
}

// Only file imports may synthesize source IDs. API responses and live
// registry adapters continue to require the provider's actual stable ID.
func prepareCatalogueRecords(records []Record) (int, error) {
	if len(records) == 0 || len(records) > 50000 {
		return 0, errors.New("Import requires 1–50000 dog records.")
	}
	generated := 0
	for i := range records {
		rec := &records[i]
		if err := validRef(rec.Ref); err != nil {
			return 0, fmt.Errorf("Record %d (dog): %w", i+1, err)
		}
		for _, parent := range []struct {
			role string
			ref  *Ref
		}{{"sire", rec.Sire}, {"dam", rec.Dam}} {
			if parent.ref != nil {
				if err := validRef(*parent.ref); err != nil {
					return 0, fmt.Errorf("Record %d (%s): %w", i+1, parent.role, err)
				}
			}
		}
		if strings.TrimSpace(rec.ID) == "" {
			rec.ID = catalogueLocalID(*rec)
			generated++
		}
		if err := validateRecord(*rec); err != nil {
			return 0, fmt.Errorf("Record %d: %w", i+1, err)
		}
	}
	return generated, nil
}
