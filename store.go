package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	_ "github.com/lib/pq"
	"strings"
)

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

const dogCols = "id,name,COALESCE(dob::text,''),sex,colour,sire_id,dam_id"

func scanDog(s interface{ Scan(...any) error }) (Dog, error) {
	var d Dog
	e := s.Scan(&d.ID, &d.Name, &d.DOB, &d.Sex, &d.Colour, &d.SireID, &d.DamID)
	return d, e
}
func dogByID(ctx context.Context, q querier, id int64) (Dog, error) {
	d, e := scanDog(q.QueryRowContext(ctx, "SELECT "+dogCols+" FROM dogs WHERE id=$1", id))
	if e != nil {
		return d, e
	}
	rows, e := q.QueryContext(ctx, "SELECT registry,number FROM registrations WHERE dog_id=$1 ORDER BY registry,number", id)
	if e != nil {
		return d, e
	}
	defer rows.Close()
	d.Registrations = []Ref{}
	for rows.Next() {
		var r Ref
		if e = rows.Scan(&r.Registry, &r.Registration); e != nil {
			return d, e
		}
		d.Registrations = append(d.Registrations, r)
	}
	return d, rows.Err()
}
func lock(ctx context.Context, tx *sql.Tx) error {
	_, e := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(6841932)")
	return e
}

var errConflict = errors.New("identity conflict")

func conflict(ctx context.Context, q querier, id int64, source, sid, reason string, payload any) error {
	logger(ctx).Warn("identity or relationship conflict", "affected_dog_id",id,"reason",reason)
	_, e := q.ExecContext(ctx, `INSERT INTO conflicts(dog_id,source,source_id,reason,payload) VALUES(NULLIF($1,0),$2,$3,$4,$5) ON CONFLICT(dog_id,source,source_id,reason) DO UPDATE SET payload=EXCLUDED.payload,resolved=CASE WHEN conflicts.payload=EXCLUDED.payload THEN conflicts.resolved ELSE false END,resolution=CASE WHEN conflicts.payload=EXCLUDED.payload THEN conflicts.resolution ELSE '' END,resolved_at=CASE WHEN conflicts.payload=EXCLUDED.payload THEN conflicts.resolved_at ELSE NULL END`, id, source, sid, reason, string(jsonBytes(payload)))
	return e
}
func idsFor(ctx context.Context, q querier, query string, args ...any) ([]int64, error) {
	rows, e := q.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if e = rows.Scan(&id); e != nil {
			return nil, e
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Find existing canonical identities without changing any data. Used both
// by normal resolution and by the explicit candidate review.
func stableProfilePrefix(source,id string)string{
 switch source{case wdSource:return wdStableID(id);case baSource:return baStableID(id)}
 return ""
}

func identityOwners(ctx context.Context,q querier,source string,r Ref)(map[int64]bool,error){
	set := map[int64]bool{}
	add := func(ids []int64) {
		for _, id := range ids {
			set[id] = true
		}
	}
	if source != "" && r.ID != "" {
		var ids []int64
		var e error
		if stable:=stableProfilePrefix(source,r.ID);stable!="" {
			ids,e=idsFor(ctx,q,"SELECT DISTINCT dog_id FROM observations WHERE source=$1 AND split_part(source_id,'/',1)=$2",source,stable)
		}else{
			ids,e=idsFor(ctx,q,"SELECT dog_id FROM observations WHERE source=$1 AND source_id=$2",source,r.ID)
		}
		if e != nil {
			return nil, e
		}
		add(ids)
	}
	if registrationKey(r) != "" {
		ids, e := idsFor(ctx, q, "SELECT dog_id FROM registrations WHERE registry=$1 AND number=$2", normalize(r.Registry), normalize(r.Registration))
		if e != nil {
			return nil, e
		}
		add(ids)
	}
	if len(set) == 0 && r.DOB != "" {
		ids, e := idsFor(ctx, q, `SELECT id FROM dogs WHERE norm=$1 AND dob=$2::date AND (sex='' OR $3='' OR sex=$3)`, normalize(r.Name), r.DOB, r.Sex)
		if e != nil {
			return nil, e
		}
		// Distinct incompatible numbers from the same registry are contrary evidence. LOF variants can be compatible, but never supply an exact ownership match by themselves.
		for _, id := range ids {
			d, e := dogByID(ctx, q, id)
			if e != nil {
				return nil, e
			}
			ok := true
			for _, reg := range d.Registrations {
				if r.Registry != "" && reg.Registry == normalize(r.Registry) && reg.NumberDifferent(r) {
					ok = false
				}
			}
			if ok {
				set[id] = true
			}
		}
	}
 return set,nil
}

// Resolve only by explicit source identity, registry identity, or exact name + birth date.
// preferred is an already selected dog, used only after the caller validates candidate uniqueness.
func resolve(ctx context.Context, tx *sql.Tx, source string, r Ref, preferred int64) (int64, error) {
 if e:=validRef(r);e!=nil{return 0,e}
 set,e:=identityOwners(ctx,tx,source,r);if e!=nil{return 0,e}
	if preferred != 0 {
		set[preferred] = true
	}
	if len(set) > 1 {
		return 0, errConflict
	}
	var id int64
	for k := range set {
		id = k
	}
	existing := id != 0
	changedIdentity := false
	if id != 0 {
		d, e := dogByID(ctx, tx, id)
		if e != nil {
			return 0, e
		}
		if !compatible(d, r) {
			return 0, errConflict
		}
		for _, reg := range d.Registrations {
			if r.Registry != "" && reg.Registry == normalize(r.Registry) && reg.NumberDifferent(r) {
				return 0, errConflict
			}
		}
		changedIdentity = d.DOB == "" && r.DOB != "" || d.Sex == "" && r.Sex != ""
		_, e = tx.ExecContext(ctx, `UPDATE dogs SET dob=COALESCE(dob,NULLIF($2,'')::date), sex=CASE WHEN sex='' THEN $3 ELSE sex END WHERE id=$1`, id, r.DOB, r.Sex)
		if e != nil {
			return 0, e
		}
	} else {
		e := tx.QueryRowContext(ctx, `INSERT INTO dogs(name,norm,dob,sex) VALUES($1,$2,NULLIF($3,'')::date,$4) RETURNING id`, r.Name, normalize(r.Name), r.DOB, r.Sex).Scan(&id)
		if e != nil {
			return 0, e
		}
	}
	if registrationKey(r) != "" {
		result, e := tx.ExecContext(ctx, `INSERT INTO registrations(registry,number,dog_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, normalize(r.Registry), normalize(r.Registration), id)
		if e != nil { return 0, e }
		n, e := result.RowsAffected()
		if e != nil { return 0, e }
		changedIdentity = changedIdentity || n > 0
	}
	if source != "" && r.ID != "" {
		result, e := tx.ExecContext(ctx, `INSERT INTO observations(source,source_id,dog_id,payload) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, source, r.ID, id, string(jsonBytes(r)))
		if e != nil { return 0, e }
		n, e := result.RowsAffected()
		if e != nil { return 0, e }
		changedIdentity = changedIdentity || n > 0
	}
	if existing && changedIdentity {
		if e := invalidateAncestorSearch(ctx, tx, id); e != nil { return 0, e }
	}
	return id, nil
}
func (r Ref) NumberDifferent(other Ref) bool {
	if normalize(r.Registry)==normalize(other.Registry) {
		return !sameRegistrationNumber(r.Registry,r.Registration,other.Registration)
	}
	return normalize(r.Registration) != normalize(other.Registration)
}
func storeRecord(ctx context.Context, tx *sql.Tx, source string, rec Record, preferred int64) (int64, error) {
	id, e := resolve(ctx, tx, source, rec.Ref, preferred)
	if e != nil {
		return 0, e
	}
	d,e:=dogByID(ctx,tx,id)
	if e!=nil{return 0,e}
	if e=recordValueConflicts(ctx,tx,d,source,rec,"name","colour");e!=nil{return 0,e}
	if _, e = tx.ExecContext(ctx, `UPDATE dogs SET colour=CASE WHEN colour='' THEN $2 ELSE colour END WHERE id=$1`, id, rec.Colour); e != nil {
		return 0, e
	}
	_, e = tx.ExecContext(ctx, `UPDATE observations SET payload=$3,observed_at=now() WHERE source=$1 AND source_id=$2`, source, rec.ID, string(jsonBytes(rec)))
	return id, e
}
func setParent(ctx context.Context, tx *sql.Tx, child, parent int64, role, source, sid string, payload any) error {
	if role != "sire" && role != "dam" {
		return errors.New("invalid parent role")
	}
	childDog, e := dogByID(ctx, tx, child)
	if e != nil {
		return e
	}
	parentDog, e := dogByID(ctx, tx, parent)
	if e != nil {
		return e
	}
	var old, other *int64
	if role == "sire" {
		old, other = childDog.SireID, childDog.DamID
	} else {
		old, other = childDog.DamID, childDog.SireID
	}
	reason := ""
	if child == parent || other != nil && *other == parent {
		reason = "invalid parent relationship"
	}
	if old != nil && *old != parent {
		reviewed,err:=rejectedParentID(ctx,tx,child,*old,parent,role)
		if err!=nil{return err}
		if reviewed{return errConflict}
		reason = "conflicting " + role
	}
	if role == "sire" && parentDog.Sex == "F" || role == "dam" && parentDog.Sex == "M" {
		reason = "parent sex conflict"
	}
	if childDog.DOB != "" && parentDog.DOB != "" && parentDog.DOB >= childDog.DOB {
		reason = "parent birth date not earlier than child"
	}
	if reason == "" {
		var cycle bool
		e = tx.QueryRowContext(ctx, `WITH RECURSIVE a(id) AS (SELECT $1::bigint UNION SELECT p.id FROM a JOIN dogs d ON d.id=a.id CROSS JOIN LATERAL (VALUES(d.sire_id),(d.dam_id)) p(id) WHERE p.id IS NOT NULL) SELECT EXISTS(SELECT 1 FROM a WHERE id=$2)`, parent, child).Scan(&cycle)
		if e != nil {
			return e
		}
		if cycle {
			reason = "pedigree cycle"
		}
	}
	if reason != "" {
		if e = conflict(ctx, tx, child, source, sid, reason, payload); e != nil {
			return e
		}
		return errConflict
	}
	_, e = tx.ExecContext(ctx, "UPDATE dogs SET "+role+"_id=$2 WHERE id=$1", child, parent)
	if e != nil { return e }
	if old == nil || *old != parent {
		return invalidateAncestorSearch(ctx, tx, child)
	}
	return nil
}
func addParent(ctx context.Context, tx *sql.Tx, child int64, ref *Ref, role, source, sid string) (int64, error) {
	if ref == nil {
		return 0, nil
	}
	r := *ref
	if r.Sex == "" {
		if role == "sire" {
			r.Sex = "M"
		} else {
			r.Sex = "F"
		}
	}
	d, e := dogByID(ctx, tx, child)
	if e != nil {
		return 0, e
	}
	old := d.SireID
	if role == "dam" {
		old = d.DamID
	}
	var preferred int64
	if old != nil {
		p, e := dogByID(ctx, tx, *old)
		if e != nil {
			return 0, e
		}
		if normalize(p.Name) == normalize(r.Name) && compatible(p, r) {
			preferred = p.ID
		} else {
			reviewed,err:=rejectedParentReport(ctx,tx,child,*old,role,source,r)
			if err!=nil{return 0,err}
			if reviewed{return 0,nil}
			if e = conflict(ctx, tx, child, source, sid, "conflicting "+role, r); e != nil {
				return 0, e
			}
			return 0, nil
		}
	}
	id, e := resolve(ctx, tx, source, r, preferred)
	if errors.Is(e, errConflict) {
		return 0, conflict(ctx, tx, child, source, sid, "ambiguous "+role, r)
	}
	if e != nil {
		return 0, e
	}
	e = setParent(ctx, tx, child, id, role, source, sid, r)
	if errors.Is(e, errConflict) {
		return 0, nil
	}
	return id, e
}
func validateRoot(r Root) error {
	if r.AncestorLimit < 0 || r.AncestorLimit > 100 || r.OffspringLimit < 0 || r.OffspringLimit > 100 {
		return errors.New("generation limit must be 0–100")
	}
	if r.RefreshHours < 1 || r.RefreshHours > 8760 {
		return errors.New("refresh hours must be 1–8760")
	}
	return nil
}
func scanRoot(s interface{ Scan(...any) error }) (Root, error) {
	var r Root
	e := s.Scan(&r.DogID, &r.Ancestors, &r.AncestorLimit, &r.MissingAncestorsOnly, &r.Offspring, &r.OffspringLimit, &r.OffspringAncestors, &r.Enabled, &r.RefreshHours, &r.Run, &r.NextRun, &r.Name)
	return r, e
}

const rootCols = "r.dog_id,r.ancestors,r.ancestor_limit,r.missing_ancestors_only,r.offspring,r.offspring_limit,r.offspring_ancestors,r.enabled,r.refresh_hours,r.run,r.next_run,d.name"

func getRoot(ctx context.Context, q querier, id int64) (Root, error) {
	return scanRoot(q.QueryRowContext(ctx, "SELECT "+rootCols+" FROM roots r JOIN dogs d ON d.id=r.dog_id WHERE r.dog_id=$1", id))
}
func putRoot(ctx context.Context, tx *sql.Tx, r Root) error {
	if e := validateRoot(r); e != nil {
		return e
	}
	_, e := tx.ExecContext(ctx, `INSERT INTO roots(dog_id,ancestors,ancestor_limit,missing_ancestors_only,offspring,offspring_limit,offspring_ancestors,enabled,refresh_hours) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(dog_id) DO UPDATE SET ancestors=EXCLUDED.ancestors,ancestor_limit=EXCLUDED.ancestor_limit,missing_ancestors_only=EXCLUDED.missing_ancestors_only,offspring=EXCLUDED.offspring,offspring_limit=EXCLUDED.offspring_limit,offspring_ancestors=EXCLUDED.offspring_ancestors,enabled=EXCLUDED.enabled,refresh_hours=EXCLUDED.refresh_hours,next_run=now(),run=roots.run+1`, r.DogID, r.Ancestors, r.AncestorLimit, r.MissingAncestorsOnly, r.Offspring, r.OffspringLimit, r.OffspringAncestors, r.Enabled, r.RefreshHours)
	return e
}
func enqueue(ctx context.Context, q querier, r Root, dog int64, direction string, depth int) error {
	// A rediscovered shorter route must not override a user pause or
	// resurrect a cancelled task in this run. Preserve a paused task's
	// cooldown and retry history while updating its remaining depth.
	_, e := q.ExecContext(ctx, `INSERT INTO jobs(root_id,run,dog_id,direction,depth) VALUES($1,$2,$3,$4,$5)
		ON CONFLICT(root_id,run,dog_id,direction) DO UPDATE SET
		depth=EXCLUDED.depth,
		state=CASE WHEN jobs.state='paused' THEN 'paused' ELSE 'queued' END,
		attempts=CASE WHEN jobs.state='paused' THEN jobs.attempts ELSE 0 END,
		available_at=CASE WHEN jobs.state='paused' THEN jobs.available_at ELSE now() END,
		lease_until=NULL,error=CASE WHEN jobs.state='paused' THEN jobs.error ELSE '' END,
		updated_at=now()
		WHERE jobs.depth>EXCLUDED.depth AND jobs.state<>'cancelled'`, r.DogID, r.Run, dog, direction, depth)
	return e
}
func startRun(ctx context.Context, tx *sql.Tx, id int64) error {
	if _, e := tx.ExecContext(ctx, `UPDATE roots SET run=run+1,next_run=now()+refresh_hours*interval '1 hour' WHERE dog_id=$1 AND enabled`, id); e != nil {
		return e
	}
	r, e := getRoot(ctx, tx, id)
	if e != nil {
		return e
	}
	if !r.Enabled {
		return nil
	}
	if r.Ancestors {
		if e = enqueue(ctx, tx, r, id, "up", 0); e != nil {
			return e
		}
	}
	if r.Offspring {
		if e = enqueue(ctx, tx, r, id, "down", 0); e != nil {
			return e
		}
	}
	if !r.Ancestors && !r.Offspring {
		return enqueue(ctx, tx, r, id, "self", 0)
	}
	return nil
}
func sourceName(s string) error {
	if strings.TrimSpace(s) != s || len(s) == 0 || len(s) > 80 || s == "api" {
		return fmt.Errorf("source name must be 1–80 characters and cannot be api")
	}
	return nil
}
