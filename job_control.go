package main

import "net/http"

func (a App) jobAction(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	a.changeJobs(w, r, &id)
}

func (a App) bulkJobAction(w http.ResponseWriter, r *http.Request) {
	// A nil ID selects every eligible job in current runs, regardless of
	// which page is displayed. The operation is one atomic database update.
	a.changeJobs(w, r, nil)
}

// Change only tasks that have not been claimed, or that the user paused.
// Serialise against root changes and pedigree discoveries; the conditional
// UPDATE also competes safely with the worker's row-level claim.
func (a App) changeJobs(w http.ResponseWriter, r *http.Request, id *int64) {
	var input struct {
		Action string `json:"action"`
	}
	if !decode(w, r, &input) {
		return
	}
	var target string
	switch input.Action {
	case "pause":
		target = "paused"
	case "resume":
		target = "queued"
	case "cancel":
		target = "cancelled"
	default:
		problem(w, http.StatusBadRequest, "Action must be pause, resume or cancel")
		return
	}
	ctx := r.Context()
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		a.fail(w, err)
		return
	}
	defer tx.Rollback()
	if err = lock(ctx, tx); err != nil {
		a.fail(w, err)
		return
	}
	result, err := tx.ExecContext(ctx, `UPDATE jobs j SET state=$2,lease_until=NULL,updated_at=now(),
		error=CASE WHEN $2='cancelled' THEN 'Cancelled by user' ELSE j.error END
		FROM roots r WHERE ($1::bigint IS NULL OR j.id=$1) AND r.dog_id=j.root_id AND r.run=j.run
		AND (($2='paused' AND j.state='queued')
			OR ($2='queued' AND j.state='paused' AND r.enabled)
			OR ($2='cancelled' AND j.state IN ('queued','paused')))`, id, target)
	if err != nil {
		a.fail(w, err)
		return
	}
	count, err := result.RowsAffected()
	if err != nil {
		a.fail(w, err)
		return
	}
	if id != nil && count == 0 {
		// A stale browser must not modify a running or superseded task.
		var current string
		err = tx.QueryRowContext(ctx, `SELECT j.state FROM jobs j JOIN roots r
			ON r.dog_id=j.root_id AND r.run=j.run WHERE j.id=$1`, *id).Scan(&current)
		if err != nil {
			a.fail(w, err)
			return
		}
		problem(w, http.StatusConflict, "Task cannot be "+map[string]string{
			"pause": "paused", "resume": "resumed", "cancel": "cancelled",
		}[input.Action]+" in its current state ("+current+"). Refresh the queue.")
		return
	}
	if err = tx.Commit(); err != nil {
		a.fail(w, err)
		return
	}
	if id == nil {
		logger(ctx).Info("indexing queue changed by user", "action", input.Action, "state", target, "affected", count)
		writeJSON(w, http.StatusOK, map[string]any{"affected": count, "state": target})
		return
	}
	logger(ctx).Info("indexing task changed by user", "job_id", *id, "action", input.Action, "state", target)
	writeJSON(w, http.StatusOK, map[string]any{"id": *id, "state": target})
}
