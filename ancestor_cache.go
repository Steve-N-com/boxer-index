package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"sort"
)

// A source configuration change makes previous successful searches unsuitable
// for pruning a branch. Store a hash only, never the API URL or credentials.
func (w Worker) ancestorSourceScope(ctx context.Context, q querier) (string, error) {
	var revision int64
	if err := q.QueryRowContext(ctx, "SELECT revision FROM ancestor_cache_revision WHERE id=1 FOR SHARE").Scan(&revision); err != nil {
		return "", err
	}
	sources := make([]string, 0, len(w.Registries))
	for _, registry := range w.Registries {
		sources = append(sources, registry.Info.ID)
		for _, catalogue := range registry.exhibitionURLs {sources = append(sources, registry.Info.ID+"="+catalogue)}
		for _, archive := range registry.archiveURLs {sources=append(sources,registry.Info.ID+"=archive:"+archive)}
		for _, archive := range registry.afExtraURLs {sources=append(sources,registry.Info.ID+"=litter:"+archive)}
		for _, archive := range registry.breederArchives {sources=append(sources,registry.Info.ID+"="+archive.URL+"="+archive.Format+"="+archive.Affix)}
	}
	sort.Strings(sources)
	return fmt.Sprintf("%d:%x", revision, sha256.Sum256(jsonBytes([]any{w.Connector.Base, w.Connector.Token, sources}))), nil
}

func ancestorDirection(direction string) bool {
	return direction == "up" || direction == "up-offspring"
}

func remainingAncestorDepth(r Root, j Job) int {
	if r.AncestorLimit == 0 {
		return -1 // unlimited
	}
	return max(0, r.AncestorLimit-j.Depth)
}

func ancestorRecordFresh(ctx context.Context, q querier, dogID int64, scope string, hours int, needsParents bool) (bool, error) {
	var fresh bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM ancestor_index_cache WHERE dog_id=$1 AND source_scope=$2
		AND (CASE WHEN $4::boolean THEN parents_indexed_at ELSE indexed_at END)>=now()-$3::int*interval '1 hour'
	)`, dogID, scope, hours, needsParents).Scan(&fresh)
	return fresh, err
}

// Check the requested depth against the currently linked pedigree. A previous
// generation boundary or an interrupted run may have left unindexed parents.
// For unlimited traversal, UNION visits each distinct dog once, even in a
// pedigree with repeated ancestors. Finite traversal deduplicates dog/depth.
func ancestorBranchFresh(ctx context.Context, q querier, dogID int64, scope string, hours, remaining int) (bool, error) {
	var fresh bool
	if remaining < 0 {
		err := q.QueryRowContext(ctx, `WITH RECURSIVE lineage(id) AS (
			SELECT $1::bigint
			UNION
			SELECT p.id FROM lineage l JOIN dogs d ON d.id=l.id
			CROSS JOIN LATERAL (VALUES(d.sire_id),(d.dam_id)) p(id) WHERE p.id IS NOT NULL
		) SELECT NOT EXISTS (
			SELECT 1 FROM lineage l LEFT JOIN ancestor_index_cache c ON c.dog_id=l.id
			WHERE c.source_scope IS DISTINCT FROM $2 OR c.parents_indexed_at IS NULL
			OR c.parents_indexed_at<now()-$3::int*interval '1 hour'
		)`, dogID, scope, hours).Scan(&fresh)
		return fresh, err
	}
	err := q.QueryRowContext(ctx, `WITH RECURSIVE lineage(id,depth) AS (
		SELECT $1::bigint,0
		UNION
		SELECT p.id,l.depth+1 FROM lineage l JOIN dogs d ON d.id=l.id
		CROSS JOIN LATERAL (VALUES(d.sire_id),(d.dam_id)) p(id)
		WHERE p.id IS NOT NULL AND l.depth<$4::int
	) SELECT NOT EXISTS (
		SELECT 1 FROM lineage l LEFT JOIN ancestor_index_cache c ON c.dog_id=l.id
		WHERE c.source_scope IS DISTINCT FROM $2 OR
		(CASE WHEN l.depth=$4::int THEN c.indexed_at ELSE c.parents_indexed_at END) IS NULL OR
		(CASE WHEN l.depth=$4::int THEN c.indexed_at ELSE c.parents_indexed_at END)<now()-$3::int*interval '1 hour'
	)`, dogID, scope, hours, remaining).Scan(&fresh)
	return fresh, err
}

// Only a completed, verified ancestor job can make a dog fresh. A job at the
// generation boundary refreshes its record but not its unvisited parents.
func rememberAncestorSearch(ctx context.Context, q querier, dogID int64, scope string, searchedParents bool) error {
	_, err := q.ExecContext(ctx, `INSERT INTO ancestor_index_cache(dog_id,source_scope,indexed_at,parents_indexed_at)
		VALUES($1,$2,now(),CASE WHEN $3::boolean THEN now() END)
		ON CONFLICT(dog_id) DO UPDATE SET
		source_scope=EXCLUDED.source_scope,indexed_at=EXCLUDED.indexed_at,
		parents_indexed_at=CASE
			WHEN EXCLUDED.parents_indexed_at IS NOT NULL THEN EXCLUDED.parents_indexed_at
			WHEN ancestor_index_cache.source_scope=EXCLUDED.source_scope THEN ancestor_index_cache.parents_indexed_at
			ELSE NULL END`, dogID, scope, searchedParents)
	return err
}

func invalidateAncestorSearch(ctx context.Context, q querier, dogID int64) error {
	_, err := q.ExecContext(ctx, "DELETE FROM ancestor_index_cache WHERE dog_id=$1", dogID)
	return err
}

// In normal mode the explicitly selected root always refreshes. A recently indexed ancestor
// never needs another network search just to traverse its saved parent links.
// Prune the whole branch when its requested depth is fresh; otherwise queue
// only its existing parents, which will independently check their freshness.
func (w Worker) reuseAncestor(ctx context.Context, j Job, scope string) (bool, error) {
	tx, err := w.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err = lock(ctx, tx); err != nil {
		return false, err
	}
	current, err := getRoot(ctx, tx, j.RootID)
	if errors.Is(err, sql.ErrNoRows) { return true, nil }
	if err != nil {
		return false, err
	}
	if current.Run != j.Run || !current.Enabled {
		return true, nil
	}
	var active bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM jobs WHERE id=$1 AND attempts=$2 AND state='running' AND lease_until>now())", j.ID, j.Attempts).Scan(&active); err != nil {
		return false, err
	}
	if !active {
		return true, nil
	}
	// Missing-only mode deliberately ignores freshness: even a recently
	// searched incomplete pedigree needs another lookup. Follow every saved
	// branch, including when a missing-parent search later fails. Never
	// enqueue parents outside the original generation limit.
	if current.MissingAncestorsOnly {
		d, err := dogByID(ctx, tx, j.DogID)
		if err != nil { return false, err }
		if remainingAncestorDepth(current,j) != 0 {
			for _, parent := range []*int64{d.SireID,d.DamID} {
				if parent != nil {
					if err = enqueue(ctx,tx,current,*parent,j.Direction,j.Depth+1); err != nil { return false,err }
				}
			}
		}
		if d.SireID == nil || d.DamID == nil {
			return false, tx.Commit()
		}
		if _,err = tx.ExecContext(ctx,"UPDATE jobs SET state='done',error='Both parents already known; reused saved parent links',lease_until=NULL,updated_at=now() WHERE id=$1 AND attempts=$2 AND state='running'",j.ID,j.Attempts); err != nil { return false,err }
		if err = tx.Commit(); err != nil { return false,err }
		logger(ctx).Info("ancestor lookup skipped", "reason","both parents already known","remaining_generations",remainingAncestorDepth(current,j))
		return true,nil
	}
	// Recheck the revision under the lock: imports or changed settings can
	// invalidate a cache hit between job claim and this transaction.
	currentScope, err := w.ancestorSourceScope(ctx, tx)
	if err != nil {
		return false, err
	}
	if currentScope != scope {
		return false, nil
	}
	remaining := remainingAncestorDepth(current, j)
	fresh, err := ancestorRecordFresh(ctx, tx, j.DogID, scope, current.RefreshHours, remaining != 0)
	if err != nil || !fresh {
		return false, err
	}
	branchFresh, err := ancestorBranchFresh(ctx, tx, j.DogID, scope, current.RefreshHours, remaining)
	if err != nil {
		return false, err
	}
	note := "Ancestor branch already indexed recently; skipped"
	if !branchFresh && remaining != 0 {
		d, err := dogByID(ctx, tx, j.DogID)
		if err != nil {
			return false, err
		}
		for _, parent := range []*int64{d.SireID, d.DamID} {
			if parent != nil {
				if err = enqueue(ctx, tx, current, *parent, j.Direction, j.Depth+1); err != nil {
					return false, err
				}
			}
		}
		note = "Ancestor indexed recently; reused saved parent links"
	}
	_, err = tx.ExecContext(ctx, "UPDATE jobs SET state='done',error=$3,lease_until=NULL,updated_at=now() WHERE id=$1 AND attempts=$2 AND state='running'", j.ID, j.Attempts, note)
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	logger(ctx).Info("ancestor search reused", "branch_skipped", branchFresh, "refresh_hours", current.RefreshHours, "remaining_generations", remaining)
	return true, nil
}


// A manually changed profile hint can uncover new pedigree information.
func setRegistrySeed(ctx context.Context, tx *sql.Tx, dogID int64, source, id string) error {
	var result sql.Result
	var err error
	if id == "" {
		result, err = tx.ExecContext(ctx, "DELETE FROM registry_seeds WHERE dog_id=$1 AND source=$2", dogID, source)
	} else {
		result, err = tx.ExecContext(ctx, `INSERT INTO registry_seeds(dog_id,source,source_id) VALUES($1,$2,$3)
			ON CONFLICT(dog_id,source) DO UPDATE SET source_id=EXCLUDED.source_id
			WHERE registry_seeds.source_id IS DISTINCT FROM EXCLUDED.source_id`, dogID, source, id)
	}
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n > 0 {
		return invalidateAncestorSearch(ctx, tx, dogID)
	}
	return nil
}
