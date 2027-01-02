package main

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/lib/pq"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Sourced struct {
	Source    string
	Record    Record
	Filenames []string
	LookupURL string
}
type Connector struct {
	Base, Token string
	Client      *http.Client
	Gate        *sourceGate
}

func (c Connector) fetch(ctx context.Context, d Dog, offspring bool) (recordsOut []Sourced, err error) {
	if c.Base == "" {
		return nil, nil
	}
	l:=logger(ctx).With("source","authorised-api","offspring",offspring)
	start:=time.Now()
	status:=0
	l.Info("authorised API lookup started")
	defer func(){
		if err!=nil{l.Warn("authorised API lookup failed","status",status,"duration",time.Since(start),"error",safeLogError(err))}else{l.Info("authorised API lookup completed","status",status,"records",len(recordsOut),"duration",time.Since(start))}
	}()
	u, e := url.Parse(strings.TrimRight(c.Base, "/"))
	if e != nil {
		return nil, e
	}
	if u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil {
		return nil, errors.New("invalid authorised API URL")
	}
	path := "/search"
	if offspring {
		path = "/offspring"
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	q := u.Query()
	q.Set("name", d.Name)
	q.Set("dob", d.DOB)
	if len(d.Registrations) > 0 {
		q.Set("registry", d.Registrations[0].Registry)
		q.Set("registration", d.Registrations[0].Registration)
	}
	u.RawQuery = q.Encode()
	// Never persist arbitrary configured query parameters or bearer credentials.
	// Use only the actual endpoint and the dog-specific lookup parameters.
	lookup := *u
	lookup.Fragment = ""
	lookupQuery := url.Values{"name": {d.Name}, "dob": {d.DOB}}
	if len(d.Registrations) > 0 {
		lookupQuery.Set("registry", d.Registrations[0].Registry)
		lookupQuery.Set("registration", d.Registrations[0].Registration)
	}
	lookup.RawQuery = lookupQuery.Encode()
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Accept", "application/json")
	// Identify the application rather than impersonating a browser.
	req.Header.Set("User-Agent", "Boxer-Index (+https://github.com/Steve-N-com/boxer-index)")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if c.Gate == nil {
		return nil, errors.New("online source pacing is not configured")
	}
	reservation, e := c.Gate.acquire(ctx)
	if e != nil {
		return nil, e
	}
	var delay time.Duration
	failures := 0
	// Use a short independent context even when a request is cancelled; the
	// reservation must record the cooldown before another dog may be fetched.
	defer func() {
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if finishErr := c.Gate.finish(finishCtx, reservation, delay, failures); finishErr != nil {
			err = errors.Join(err, fmt.Errorf("save online source cooldown: %w", finishErr))
			recordsOut = nil
		}
	}()
	resp, e := traceHTTPDo(ctx,c.Client,req,"authorised-api","http")
	if e != nil {
		failures, delay = sourceBackoff(reservation.failures, 0, 0)
		// The request URL may contain private adapter query parameters.
		var urlErr *url.Error
		if errors.As(e, &urlErr) {
			e = urlErr.Err
		}
		return nil, fmt.Errorf("authorised API request failed: %w", e)
	}
	defer resp.Body.Close()
	status=resp.StatusCode
	if resp.StatusCode != 200 {
		retry := retryAfter(resp.Header.Get("Retry-After"), time.Now())
		if resp.StatusCode == 429 || resp.StatusCode >= 500 || resp.StatusCode == 401 || resp.StatusCode == 403 || retry > 0 {
			failures, delay = sourceBackoff(reservation.failures, resp.StatusCode, retry)
			return nil, fmt.Errorf("authorised API status %d; source cooldown %s", resp.StatusCode, delay)
		}
		return nil, fmt.Errorf("authorised API status %d", resp.StatusCode)
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, 8<<20+1))
	if e != nil {
		failures, delay = sourceBackoff(reservation.failures, 0, 0)
		return nil, e
	}
	if len(data) > 8<<20 {
		return nil, errors.New("API response too large")
	}
	var records []Record
	if e = json.Unmarshal(data, &records); e != nil {
		return nil, fmt.Errorf("API response: %w", e)
	}
	if len(records) > 10000 {
		return nil, errors.New("API response has too many records")
	}
	result := []Sourced{}
	for _, r := range records {
		if e = validateRecord(r); e != nil {
			return nil, fmt.Errorf("API record: %w", e)
		}
		result = append(result, Sourced{Source: "api", Record: r, LookupURL: lookup.String()})
	}
	return result, nil
}
func newConnector(base, token string) Connector {
	return Connector{Base: base, Token: token, Client: &http.Client{Timeout: sourceRequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, Gate: &sourceGate{Pacing: sourcePacing{10 * time.Second, 20 * time.Second}}}
}
func catalogueImport(ctx context.Context, tx *sql.Tx, source, filename string, records []Record) error {
	if e := sourceName(source); e != nil {
		return e
	}
	filename, e := sourceFilename(filename)
	if e != nil {
		return e
	}
	files := []string{}
	if filename != "" {
		files = append(files, filename)
	}
	if len(records) == 0 || len(records) > 50000 {
		return errors.New("import requires 1–50000 records")
	}
	for i, r := range records {
		if e := validateRecord(r); e != nil {
			return fmt.Errorf("row %d: %w", i+1, e)
		}
		_, e := tx.ExecContext(ctx, `INSERT INTO catalogue(source,source_id,norm,regkey,sire_key,dam_key,payload,filenames) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(source,source_id) DO UPDATE SET norm=EXCLUDED.norm,regkey=EXCLUDED.regkey,sire_key=EXCLUDED.sire_key,dam_key=EXCLUDED.dam_key,payload=EXCLUDED.payload,filenames=ARRAY(SELECT DISTINCT unnest(catalogue.filenames || EXCLUDED.filenames) ORDER BY 1)`, source, r.ID, normalize(r.Name), registrationKey(r.Ref), refKey(r.Sire), refKey(r.Dam), string(jsonBytes(r)), pq.Array(files))
		if e != nil {
			return e
		}
	}
	_, e = tx.ExecContext(ctx, "UPDATE ancestor_cache_revision SET revision=revision+1 WHERE id=1")
	return e
}
func parseCSV(r io.Reader) ([]Record, error) {
	c := csv.NewReader(r)
	header, e := c.Read()
	if e != nil {
		return nil, e
	}
	idx := map[string]int{}
	for i, h := range header {
		idx[strings.TrimSpace(strings.ToLower(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	for _, k := range []string{"name"} {
		if _, ok := idx[k]; !ok {
			return nil, fmt.Errorf("missing column %s", k)
		}
	}
	records := []Record{}
	for {
		row, e := c.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		get := func(k string) string {
			if i, ok := idx[k]; ok && i < len(row) {
				return strings.TrimSpace(row[i])
			}
			return ""
		}
		ref := func(p string) Ref {
			return Ref{ID: get(p + "id"), Name: get(p + "name"), Registry: get(p + "registry"), Registration: get(p + "registration"), DOB: get(p + "dob"), Sex: strings.ToUpper(get(p + "sex"))}
		}
		rec := Record{Ref: ref(""), Colour: get("colour"), URL: get("url")}
		if p := ref("sire_"); p.Name != "" {
			rec.Sire = &p
		}
		if p := ref("dam_"); p.Name != "" {
			rec.Dam = &p
		}
		records = append(records, rec)
		if len(records) > 50000 {
			return nil, errors.New("too many rows")
		}
	}
	return records, nil
}
func sourceIDs(ctx context.Context, q querier, dog int64) (map[string]map[string]bool, error) {
	rows, e := q.QueryContext(ctx, "SELECT source,source_id FROM observations WHERE dog_id=$1", dog)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	m := map[string]map[string]bool{}
	for rows.Next() {
		var s, id string
		if e = rows.Scan(&s, &id); e != nil {
			return nil, e
		}
		if m[s] == nil {
			m[s] = map[string]bool{}
		}
		m[s][id] = true
	}
	return m, rows.Err()
}
func catalogueFind(ctx context.Context, db *sql.DB, d Dog, offspring bool) ([]Sourced, error) {
	args := []any{normalize(d.Name), d.ID}
	parts := []string{"norm=$1", "EXISTS(SELECT 1 FROM observations o WHERE o.dog_id=$2 AND o.source=c.source AND o.source_id=c.source_id)"}
	if offspring {
		parts = []string{"sire_key='n:'||$1", "dam_key='n:'||$1", "EXISTS(SELECT 1 FROM observations o WHERE o.dog_id=$2 AND o.source=c.source AND (c.sire_key='i:'||o.source_id OR c.dam_key='i:'||o.source_id))"}
	}
	for _, r := range d.Registrations {
		if k := registrationKey(r); k != "" {
			args = append(args, k)
			n := len(args)
			if offspring {
				parts = append(parts, fmt.Sprintf("sire_key='r:'||$%d OR dam_key='r:'||$%d", n, n))
			} else {
				parts = append(parts, fmt.Sprintf("regkey=$%d", n))
			}
		}
	}
	rows, e := db.QueryContext(ctx, "SELECT source,payload,filenames FROM catalogue c WHERE "+strings.Join(parts, " OR ")+" ORDER BY source,source_id LIMIT 10001", args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := []Sourced{}
	for rows.Next() {
		var s Sourced
		var raw []byte
		if e = rows.Scan(&s.Source, &raw, pq.Array(&s.Filenames)); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(raw, &s.Record); e != nil {
			return nil, e
		}
		result = append(result, s)
	}
	if len(result) > 10000 {
		return nil, errors.New("catalogue lookup exceeds 10000 matches")
	}
	return result, rows.Err()
}
func matches(d Dog, r Ref, source string, ids map[string]map[string]bool) bool {
	if !compatible(d, r) {
		return false
	}
	if r.ID != "" && ids[source][r.ID] {
		return true
	}
	// Working-Dog numeric IDs are stable across slug and secondary-registration observations.
	if source==wdSource&&wdAnchor(r.ID,ids[source]){return true}
	if source==baSource&&baAnchor(r.ID,ids[source]){return true}
	// Both UK clubs publish the same linked Northern show-dog ID.
	if other:=ukOtherSource(source);other!=""&&strings.HasPrefix(r.ID,"dog:")&&ids[other][r.ID]&&sameName(d,r){return true}
	if source == "boxeren" && boxerenAliasMatch(d, r) { return true }
	return identityMatch(d, r)
}
func sameName(d Dog, r Ref) bool { return normalize(d.Name) == normalize(r.Name) && compatible(d, r) }
func exactCandidates(d Dog, records []Sourced, ids map[string]map[string]bool) (selected []Sourced, ambiguous bool) {
	weak := []Sourced{}
	contradiction := false
	seen := map[string]bool{}
	for _, s := range records {
		k := s.Source + "\x00" + s.Record.ID
		if seen[k] {
			continue
		}
		seen[k] = true
		anchor := s.Record.ID != "" && ids[s.Source][s.Record.ID] || s.Source==baSource&&baAnchor(s.Record.ID,ids[s.Source])
		for _, reg := range d.Registrations {
			if k := registrationKey(reg); k != "" && k == registrationKey(s.Record.Ref) {
				anchor = true
			}
		}
		if anchor && !compatible(d, s.Record.Ref) {
			contradiction = true
			continue
		}
		if matches(d, s.Record.Ref, s.Source, ids) {
			selected = append(selected, s)
		} else if sameName(d, s.Record.Ref) {
			weak = append(weak, s)
		}
	}
	if len(selected) > 0 {
		// A second UK source with the same independently published profile
		// link corroborates the selected identity even without a date.
		for _,w:=range weak{
			for _,a:=range selected{
				if sharedUKProfile(a,w){selected=append(selected,w);break}
			}
		}
		// Working-Dog's second studbook observation is explicitly tied
		// to the same numeric profile, including when a known registration
		// anchored the first observation despite a spelling discrepancy.
		selectedKeys:=map[string]bool{}
		for _,a:=range selected{selectedKeys[a.Source+"\x00"+a.Record.ID]=true}
		for _,w:=range records{
			key:=w.Source+"\x00"+w.Record.ID
			if w.Source!=wdSource||selectedKeys[key]||!compatible(d,w.Record.Ref){continue}
			for _,a:=range selected{
				if wdSharedProfile(a,w){
					selected=append(selected,w);selectedKeys[key]=true;break
				}
			}
		}
		return selected, contradiction
	}
	// A name-only seed can resolve a unique candidate, or multiple records
	// that independently agree on a strong identity. Otherwise ask for a
	// registration or date of birth instead of guessing.
	if d.DOB == "" && len(d.Registrations) == 0 && len(ids) == 0 {
		if len(weak) == 1 {
			return weak, false
		}
		if len(weak) > 1 {
			for i := range weak {
				for k := i + 1; k < len(weak); k++ {
					a, b := weak[i].Record.Ref, weak[k].Record.Ref
					if !refsAgree(a, b) && !sharedUKProfile(weak[i],weak[k]) && !wdSharedProfile(weak[i],weak[k]) {
						return nil, true
					}
				}
			}
			return weak, false
		}
	}
	return nil, contradiction || len(weak) > 0
}

func refsAgree(a, b Ref) bool {
	if a.Sex != "" && b.Sex != "" && a.Sex != b.Sex || a.DOB != "" && b.DOB != "" && a.DOB != b.DOB {
		return false
	}
	ka, kb := registrationKey(a), registrationKey(b)
	if ka != "" && kb != "" && normalize(a.Registry) == normalize(b.Registry) && ka != kb {
		return false
	}
	return ka != "" && ka == kb || normalize(a.Name) == normalize(b.Name) && a.DOB != "" && a.DOB == b.DOB
}
