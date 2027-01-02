package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

type Worker struct {
	DB         *sql.DB
	Connector  Connector
	Registries []*PublicRegistry
}

func (w Worker) schedule(ctx context.Context) error {
	tx, e := w.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = lock(ctx, tx); e != nil {
		return e
	}
	ids, e := idsFor(ctx, tx, `SELECT dog_id FROM roots r WHERE enabled AND next_run<=now() AND NOT EXISTS(SELECT 1 FROM jobs j WHERE j.root_id=r.dog_id AND j.run=r.run AND j.state IN ('queued','running','paused')) LIMIT 100`)
	if e != nil {
		return e
	}
	for _, id := range ids {
		if e = startRun(ctx, tx, id); e != nil {
			return e
		}
	}
	// Jobs for obsolete root runs can never run again.
	if _, e = tx.ExecContext(ctx, `DELETE FROM jobs j USING roots r WHERE j.root_id=r.dog_id AND j.run<>r.run`); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil { return e }
	if len(ids)>0 { logger(ctx).Info("scheduled indexing runs", "roots", len(ids)) }
	return nil
}
func (w Worker) claim(ctx context.Context) (Job, error) {
	var j Job
	// Recover leases, but mark repeatedly interrupted work failed.
	_, e := w.DB.ExecContext(ctx, `UPDATE jobs SET state=CASE WHEN attempts>=5 THEN 'failed' ELSE 'queued' END,available_at=now(),lease_until=NULL,error='worker lease expired' WHERE state='running' AND lease_until<now()`)
	if e != nil {
		return j, e
	}
	e = w.DB.QueryRowContext(ctx, `WITH next AS (SELECT j.id FROM jobs j JOIN roots r ON r.dog_id=j.root_id AND r.run=j.run WHERE r.enabled AND j.state='queued' AND j.available_at<=now() AND (NOT $1 OR EXISTS(SELECT 1 FROM source_request_gate WHERE id=1 AND next_request_at<=clock_timestamp())) ORDER BY j.depth,j.id FOR UPDATE OF j SKIP LOCKED LIMIT 1) UPDATE jobs j SET state='running',attempts=attempts+1,lease_until=now()+interval '30 minutes',updated_at=now() FROM next WHERE j.id=next.id RETURNING j.id,j.root_id,j.run,j.dog_id,j.direction,j.depth,j.attempts`, w.Connector.Base != "" && len(w.Registries) == 0).Scan(&j.ID, &j.RootID, &j.Run, &j.DogID, &j.Direction, &j.Depth, &j.Attempts)
	return j, e
}
func (w Worker) fail(ctx context.Context, j Job, e error) {
	l := logger(jobLogContext(ctx,j))
	msg := safeLogError(e)
	if len(msg) > 1000 {
		msg = msg[:1000]
	}
	// Waiting for an existing shared cooldown is not a failed network attempt.
	var deferred *sourceDeferred
	if errors.As(e, &deferred) {
		l.Warn("job deferred for source cooldown", "resume_at", deferred.Until, "error", safeLogError(e))
		_, x := w.DB.ExecContext(ctx, `UPDATE jobs SET state='queued',attempts=GREATEST(0,attempts-1),error=$3,available_at=GREATEST(now(),$4),lease_until=NULL,updated_at=now() WHERE id=$1 AND attempts=$2 AND state='running'`, j.ID, j.Attempts, msg, deferred.Until)
		if x != nil {
			l.Error("job defer update failed", "error", safeLogError(x))
		}
		return
	}
	if j.Attempts >= 5 { l.Error("job attempts exhausted", "error", safeLogError(e)) } else { l.Warn("job retry scheduled", "error", safeLogError(e)) }
	_, x := w.DB.ExecContext(ctx, `UPDATE jobs SET state=CASE WHEN attempts>=5 THEN 'failed' ELSE 'queued' END,error=$3,available_at=now()+interval '30 seconds'*power(2,attempts-1),lease_until=NULL,updated_at=now() WHERE id=$1 AND attempts=$2 AND state='running'`, j.ID, j.Attempts, msg)
	if x != nil {
		l.Error("job failure state update failed", "error", safeLogError(x))
	}
}
func (w Worker) process(ctx context.Context, j Job) error {
	ctx=jobLogContext(ctx,j)
	l:=logger(ctx)
	started:=time.Now()
	l.Info("indexing job started")
	d, e := dogByID(ctx, w.DB, j.DogID)
	if e != nil {
		return e
	}
	ids, e := sourceIDs(ctx, w.DB, d.ID)
	if e != nil {
		return e
	}
	r, e := getRoot(ctx, w.DB, j.RootID)
	if errors.Is(e, sql.ErrNoRows) {
		l.Info("indexing job skipped", "reason", "root removed")
		return nil
	}
	if e != nil {
		return e
	}
	if r.Run != j.Run || !r.Enabled {
		l.Info("indexing job skipped", "reason", "root disabled or run superseded")
		return nil
	}
	isUp := ancestorDirection(j.Direction)
	var ancestorScope string
	ancestorComplete := true
	if isUp {
		ancestorScope, e = w.ancestorSourceScope(ctx, w.DB)
		if e != nil { return e }
		// Normal mode always refreshes the root; missing-only mode also
		// checks the root before looking up any sources.
		if r.MissingAncestorsOnly || j.Direction != "up" || j.Depth > 0 {
			reused, err := w.reuseAncestor(ctx, j, ancestorScope)
			if err != nil { return err }
			if reused { return nil }
		}
	}
	local, e := catalogueFind(ctx, w.DB, d, false)
	if e != nil {
		return e
	}
	var sourceWarnings []string
	remote, e := w.Connector.fetch(ctx, d, false)
	if e != nil {
		if len(w.Registries) == 0 { return e }
		sourceWarnings = append(sourceWarnings, "authorised-api: "+safeLogError(e))
	}
	l.Info("initial source candidates", "catalogue_records", len(local), "api_records", len(remote))
	all := append(local, remote...)
	publicChildren := map[string]map[string][]Sourced{}
	sourceFailed := map[string]bool{}
	manualFailures:=map[string]manualFailure{}
	wantOffspring := j.Direction == "down" && depthAllowed(j.Depth, r.OffspringLimit)
	// Each registry gets its own request budget and independent pacing gate.
	// Keep any verified records returned with an incomplete-source warning.
	lookupRegistry := func(registry *PublicRegistry, dog Dog, anchors map[string]map[string]bool) {
		source := registry.Info.ID
		if manualSupported(source) {
			reason,skip,err:=pendingManual(ctx,w.DB,j,source)
			if err!=nil{
				sourceFailed[source]=true
				sourceWarnings=append(sourceWarnings,source+": manual task lookup failed")
				return
			}
			if skip {
				sourceFailed[source]=true
				sourceWarnings=append(sourceWarnings,source+": manual query pending or already handled")
				if reason!=""{manualFailures[source]=manualFailure{reason:reason,links:manualLinks(ctx,w.DB,registry,dog,anchors)}}
				return
			}
		}
		if wantOffspring && publicChildren[source] == nil {
			publicChildren[source] = map[string][]Sourced{}
		}
		budget := 75 * time.Second
		switch source {
		case dutchSource, pedigreeOnlineSource, cdfSource, councilSource:
			budget = 100 * time.Second
		case sccSource, afSource, munichSource, northernSource, ibcSource, cediaSource, afExhibitionSource, sccExpoSource, wdSource, breederSource, baSource:
			budget = 180 * time.Second
		}
		// Reserve time to persist results before the job lease expires.
		if deadline, ok := ctx.Deadline(); ok {
			budget = min(budget, time.Until(deadline)-20*time.Second)
			if budget <= 0 {
				sourceWarnings = append(sourceWarnings, source+": job time budget exhausted")
				sourceFailed[source] = true
				return
			}
		}
		sourceLog := l.With("source", source)
		sourceStart := time.Now()
		sourceLog.Info("registry lookup started", "offspring_requested", wantOffspring, "timeout", budget)
		sourceCtx, cancel := context.WithTimeout(ctx, budget)
		found, err := registry.lookup(sourceCtx, dog, anchors, publicChildren[source])
		cancel()
		all = append(all, found...)
		childCount := 0
		for _, children := range publicChildren[source] { childCount += len(children) }
		if err != nil {
			sourceFailed[source] = true
			sourceWarnings = append(sourceWarnings, source+": "+safeLogError(err))
			if manualSupported(source) && manualActionable(err) {
				links:=manualFailedLinks(err,manualLinks(ctx,w.DB,registry,dog,anchors))
				// A successful profile followed by a failed descendants
				// lookup provides a useful exact human-browsable link.
				if source==sccSource{
					for _,item:=range found{if sccProfileID(item.Record.URL,false)!=""{links=append([]string{item.Record.URL},links...)}}
				}
				manualFailures[source]=manualFailure{reason:safeLogError(err),links:links}
			}
			sourceLog.Warn("registry lookup incomplete", "records", len(found), "offspring_candidates", childCount, "duration", time.Since(sourceStart), "error", safeLogError(err))
		} else {
			sourceLog.Info("registry lookup completed", "records", len(found), "offspring_candidates", childCount, "duration", time.Since(sourceStart))
		}
	}
	initialDog := d
	for _, registry := range w.Registries {
		lookupRegistry(registry, d, ids)
	}
	// Resolve identity first before looking for descendants, which may depend on newly
	// discovered registrations. A second lookup is performed inside this job after commit.
	tx, e := w.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = lock(ctx, tx); e != nil {
		return e
	}
	current, e := getRoot(ctx, tx, j.RootID)
	if errors.Is(e, sql.ErrNoRows) { return nil }
	if e != nil {
		return e
	}
	if current.Run != j.Run || !current.Enabled {
		l.Info("indexing job skipped", "reason", "root disabled or run superseded")
		return nil
	}
	var active bool
	if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM jobs WHERE id=$1 AND attempts=$2 AND state='running' AND lease_until>now())", j.ID, j.Attempts).Scan(&active); e != nil {
		return e
	}
	if !active {
		l.Warn("indexing job skipped", "reason", "lease no longer active")
		return nil
	}
	// Strongly anchored reports may disagree on fields even though the
	// conservative candidate matcher refuses to import their full record.
	knownDog,e:=dogByID(ctx,tx,d.ID)
	if e!=nil{return e}
 // Human decisions may have changed while the external requests were open.
 d=knownDog
 ids,e=sourceIDs(ctx,tx,d.ID);if e!=nil{return e}
 all,e=excludeSeparateIdentity(ctx,tx,d.ID,all);if e!=nil{return e}
	selected, ambiguous := exactCandidates(d, all, ids)
	l.Info("identity matching completed", "candidates",len(all),"selected",len(selected),"ambiguous",ambiguous)
	if ambiguous { l.Warn("identity review required") }

	unanchored:=false
	for _,s:=range all {
		anchored,err:=reviewAnchor(ctx,tx,d.ID,s.Source,s.Record.Ref)
		if err!=nil{return err}
		if !anchored{unanchored=true}
		if anchored{
			if e=recordValueConflicts(ctx,tx,knownDog,s.Source,s.Record,"name","dob","sex","colour","registration");e!=nil{return e}
		}
	}
	if ambiguous && unanchored {
		if e = conflict(ctx, tx, d.ID, "lookup", fmt.Sprint(d.ID), "ambiguous or insufficient identity evidence", all); e != nil {
			return e
		}
	}
	var stored []Sourced
	for _, s := range selected {
		l.Debug("storing verified record")
		_, e = storeRecord(ctx, tx, s.Source, s.Record, d.ID)
		if errors.Is(e, errConflict) {
			ancestorComplete = false
			if e = conflict(ctx, tx, d.ID, s.Source, s.Record.ID, "conflicting dog identity", s.Record); e != nil {
				return e
			}
			continue
		}
		if e != nil {
			return e
		}
		if e = saveSourceLocations(ctx, tx, d.ID, s, "record"); e != nil {
			return e
		}
		stored = append(stored, s)
		if isUp && depthAllowed(j.Depth, current.AncestorLimit) {
			for _, p := range []struct {
				ref  *Ref
				role string
			}{{s.Record.Sire, "sire"}, {s.Record.Dam, "dam"}} {
				parent, err := addParent(ctx, tx, d.ID, p.ref, p.role, s.Source, s.Record.ID)
				if err != nil {
					return err
				}
				if p.ref != nil && parent == 0 { ancestorComplete = false }
				if parent != 0 {
					l.Debug("parent relationship staged", "parent_id",parent,"role",p.role)
					if e = saveSourceLocations(ctx, tx, parent, s, p.role); e != nil {
						return e
					}
				}
			}
		}
	}
	if isUp && depthAllowed(j.Depth, current.AncestorLimit) {
		d, e = dogByID(ctx, tx, d.ID)
		if e != nil {
			return e
		}
		for _, p := range []*int64{d.SireID, d.DamID} {
			if p != nil {
				if e = enqueue(ctx, tx, current, *p, j.Direction, j.Depth+1); e != nil {
					return e
				}
			}
		}
	}
	if isUp {
		// Do not treat a failed or incomplete lookup as a fresh ancestor.
		// Mark the cache in the same transaction as the verified
		// records and parent links, while the current job is still active.
		if len(stored)>0 && !ambiguous && ancestorComplete && len(sourceWarnings)==0 {
			e = rememberAncestorSearch(ctx, tx, d.ID, ancestorScope, depthAllowed(j.Depth, current.AncestorLimit))
		} else {
			e = invalidateAncestorSearch(ctx, tx, d.ID)
		}
		if e != nil { return e }
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	// Recheck missed providers with the newly confirmed registration/date.
	// In the first pass an earlier provider may not have had enough identity
	// evidence, particularly when the root was entered by name only.
	var children, second []Sourced
	if wantOffspring {
		d, e = dogByID(ctx, w.DB, j.DogID)
		if e != nil { return e }
		ids, e = sourceIDs(ctx, w.DB, d.ID)
		if e != nil { return e }
		verifiedSources := map[string]bool{}
		for _, item := range stored { verifiedSources[item.Source] = true }
		enriched := d.DOB != initialDog.DOB || len(d.Registrations) > len(initialDog.Registrations) || d.Sex != initialDog.Sex
		if enriched {
			for _, registry := range w.Registries {
				if verifiedSources[registry.Info.ID] || sourceFailed[registry.Info.ID] { continue }
				// Reuse a previously returned compatible profile and its
				// children rather than issuing another request.
				matched := false
				for _, item := range all {
					if item.Source == registry.Info.ID && matches(d, item.Record.Ref, item.Source, ids) && poCompatible(d, item.Record.Ref) { matched = true; break }
				}
				if !matched {
					lookupRegistry(registry, d, ids)
				}
			}
		}
		// Only strong matches against the persisted identity may contribute
		// additional public records or descendant lists in this pass.
		seen := map[string]bool{}
		for _, item := range stored { seen[item.Source+"\x00"+item.Record.ID] = true }
		for _, item := range all {
			key := item.Source+"\x00"+item.Record.ID
			if seen[key] || !poCompatible(d, item.Record.Ref) || !matches(d, item.Record.Ref, item.Source, ids) { continue }
			seen[key] = true
			second = append(second, item)
		}
		local, e = catalogueFind(ctx, w.DB, d, true)
		if e != nil { return e }
		apiBudget := sourceRequestTimeout
		if deadline, ok := ctx.Deadline(); ok && len(w.Registries)>0 {
			apiBudget = min(apiBudget,time.Until(deadline)-20*time.Second)
		}
		if w.Connector.Base=="" {
			remote,e=nil,nil
		} else if apiBudget<=0 {
			remote=nil
			e=errors.New("job time budget exhausted")
		} else {
			apiCtx, cancel := context.WithTimeout(ctx,apiBudget)
			remote, e = w.Connector.fetch(apiCtx, d, true)
			cancel()
		}
		if e != nil {
			if len(w.Registries) == 0 { return e }
			sourceWarnings = append(sourceWarnings, "authorised-api offspring: "+safeLogError(e))
		}
		children = append(local, remote...)
	}
	tx, e = w.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = lock(ctx, tx); e != nil {
		return e
	}
	current, e = getRoot(ctx, tx, j.RootID)
	if errors.Is(e, sql.ErrNoRows) { return nil }
	if e != nil {
		return e
	}
	if current.Run != j.Run || !current.Enabled {
		l.Info("indexing job skipped", "reason", "root disabled or run superseded")
		return nil
	}
	if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM jobs WHERE id=$1 AND attempts=$2 AND state='running' AND lease_until>now())", j.ID, j.Attempts).Scan(&active); e != nil {
		return e
	}
	if !active {
		l.Warn("indexing job skipped", "reason", "lease no longer active")
		return nil
	}
	offspringScanned := j.Direction == "down" && depthAllowed(j.Depth, current.OffspringLimit)
	knownOffspring := 0
	if offspringScanned {
  second,e=excludeSeparateIdentity(ctx,tx,d.ID,second);if e!=nil{return e}
		for _, item := range second {
			_, e = storeRecord(ctx, tx, item.Source, item.Record, d.ID)
			if errors.Is(e, errConflict) {
				if e = conflict(ctx, tx, d.ID, item.Source, item.Record.ID, "conflicting dog identity", item.Record); e != nil { return e }
				continue
			}
			if e != nil { return e }
			if e = saveSourceLocations(ctx, tx, d.ID, item, "record"); e != nil { return e }
			stored = append(stored, item)
		}
		d, e = dogByID(ctx, tx, j.DogID)
		if e != nil { return e }
		ids, e = sourceIDs(ctx, tx, d.ID)
		if e != nil { return e }
		for _, item := range stored {
			if ids[item.Source][item.Record.ID] {
				children = append(children, publicChildren[item.Source][item.Record.ID]...)
			}
		}
		// Exhibition catalogues can mention a parent without publishing a
		// profile for that parent. Independently supplied offspring candidates
		// still pass the same persisted-identity verification below.
		for _, source := range []string{cediaSource, afExhibitionSource, sccExpoSource, breederSource, afSource} {
			children = append(children, publicChildren[source][""]...)
		}
		seenChildren := map[string]bool{}
		for _, s := range children {
			switch s.Source {
			case cediaSource,afExhibitionSource,sccExpoSource,breederSource,afSource:
				key := s.Source+"\x00"+s.Record.ID+"\x00"+string(jsonBytes(s.Record))
				if seenChildren[key] {continue}
				seenChildren[key]=true
			}
			role := ""
			if s.Record.Sire != nil && matches(d, *s.Record.Sire, s.Source, ids) {
				role = "sire"
			}
			if s.Record.Dam != nil && matches(d, *s.Record.Dam, s.Source, ids) {
				if role != "" {
					continue
				}
				role = "dam"
			}
			// Names alone are deliberately not sufficient to attach an offspring.
			if role == "" {
				if e = conflict(ctx, tx, d.ID, s.Source, s.Record.ID, "unverified offspring relationship", s.Record); e != nil {
					return e
				}
				continue
			}
			child, e := storeRecord(ctx, tx, s.Source, s.Record, 0)
			if errors.Is(e, errConflict) {
				if e = conflict(ctx, tx, d.ID, s.Source, s.Record.ID, "conflicting offspring identity", s.Record); e != nil {
					return e
				}
				continue
			}
			if e != nil {
				return e
			}
			if e = saveSourceLocations(ctx, tx, child, s, "record"); e != nil {
				return e
			}
			e = setParent(ctx, tx, child, d.ID, role, s.Source, s.Record.ID, s.Record)
			if errors.Is(e, errConflict) {
				continue
			}
			if e != nil {
				return e
			}
			l.Debug("offspring relationship staged", "child_id",child,"role",role)
			if e = saveSourceLocations(ctx, tx, d.ID, s, role); e != nil {
				return e
			}
		}
		known, e := idsFor(ctx, tx, "SELECT id FROM dogs WHERE sire_id=$1 OR dam_id=$1", d.ID)
		if e != nil {
			return e
		}
		knownOffspring = len(known)
		for _, child := range known {
			if e = enqueue(ctx, tx, current, child, "down", j.Depth+1); e != nil {
				return e
			}
			if current.OffspringAncestors {
				if e = enqueue(ctx, tx, current, child, "up-offspring", 0); e != nil {
					return e
				}
			}
		}
	}
	note := ""
	if len(stored) == 0 {
		note = "No verified source record found"
	}
	if ambiguous {
		note = "Identity review required"
	}
	if offspringScanned {
		if note != "" {
			note += "; "
		}
		note += fmt.Sprintf("%d offspring candidates; %d linked offspring", len(children), knownOffspring)
		var results []string
		for _, registry := range w.Registries {
			source := registry.Info.ID
			switch source {
			case cdfSource, ibcSource, munichSource, councilSource:
				results = append(results, source+": profile evidence only")
				continue
			}
			count, verified := 0, false
			for _, item := range stored {
				if item.Source==source && ids[source][item.Record.ID] {
					verified=true
					count+=len(publicChildren[source][item.Record.ID])
				}
			}
			status := fmt.Sprintf("%d", count)
			if sourceFailed[source] { status+=" (incomplete)" } else if !verified { status="no verified profile" }
			results=append(results,source+": "+status)
		}
		if len(results)>0 { note+="; sources: "+strings.Join(results,", ") }
	}
	if len(sourceWarnings) > 0 {
		if note != "" {
			note += "; "
		}
		note += strings.Join(sourceWarnings, "; ")
		if len(note) > 1000 {
			note = note[:1000]
		}
	}

	if e=saveManualFailures(ctx,tx,j,manualFailures);e!=nil{return e}
	if len(manualFailures)>0{
		note=fmt.Sprintf("%d manual queries; ",len(manualFailures))+note
	}
	_, e = tx.ExecContext(ctx, `UPDATE jobs SET state='done',error=$3,lease_until=NULL,updated_at=now() WHERE id=$1 AND attempts=$2 AND state='running'`, j.ID, j.Attempts, note)
	if e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {return e}
	l.Info("indexing job completed", "selected_records",len(stored),"offspring_candidates",len(children),"linked_offspring",knownOffspring,"source_warnings",len(sourceWarnings),"ambiguous",ambiguous,"duration",time.Since(started))
	return nil
}
func (w Worker) Run(ctx context.Context) {
	slog.Info("indexing worker started")
	defer slog.Info("indexing worker stopped")
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	last := time.Time{}
	for {
		if ctx.Err() != nil {
			return
		}
		if time.Since(last) > 10*time.Second {
			if e := w.schedule(ctx); e != nil {
				slog.Error("indexing scheduling failed", "error",safeLogError(e))
			}
			last = time.Now()
		}
		j, e := w.claim(ctx)
		if errors.Is(e, sql.ErrNoRows) {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			continue
		}
		if e != nil {
			slog.Error("indexing job claim failed", "error",safeLogError(e))
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			continue
		}
		c, cancel := context.WithTimeout(ctx, 29*time.Minute+30*time.Second)
		e = w.process(c, j)
		cancel()
		if e != nil {
			logger(jobLogContext(ctx,j)).Error("indexing job failed", "error",safeLogError(e))
			f, done := context.WithTimeout(context.Background(), 5*time.Second)
			w.fail(f, j, e)
			done()
		}
	}
}
