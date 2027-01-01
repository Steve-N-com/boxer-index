package main

import (
	"context"
	"database/sql"
)

// Filter the entire unresolved queue, not just the conflicts on the current
// page. Search only the canonical dog name (using the same normalization as
// the Dogs page); unresolved conflicts without a dog still appear unfiltered.
const conflictListFilter = ` FROM conflicts WHERE NOT resolved
 AND ($1='' OR EXISTS (SELECT 1 FROM dogs d WHERE d.id=conflicts.dog_id AND d.norm LIKE '%'||$1||'%'))
 AND ($2='' OR reason=$2)`

type conflictPage struct {
	pageResult[reviewItem]
	Types []string `json:"types"`
}

func listConflicts(ctx context.Context, db *sql.DB, name, reason string, p pageRequest) (conflictPage, error) {
	result := conflictPage{Types: []string{}}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	name = normalize(name)
	var total int64
	if err = tx.QueryRowContext(ctx, "SELECT count(*)"+conflictListFilter, name, reason).Scan(&total); err != nil {
		return result, err
	}
	result.pageResult = newPage[reviewItem](p, total)

	// Keep all conflict types available even when a name or type is selected.
	// Discover types dynamically, including new reasons introduced by sources.
	rows, err := tx.QueryContext(ctx, "SELECT DISTINCT reason FROM conflicts WHERE NOT resolved ORDER BY reason")
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var reason string
		if err = rows.Scan(&reason); err != nil {
			rows.Close()
			return result, err
		}
		result.Types = append(result.Types, reason)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}

	rows, err = tx.QueryContext(ctx, "SELECT "+reviewCols+conflictListFilter+" ORDER BY created_at DESC,id DESC LIMIT $3 OFFSET $4", name, reason, result.PageSize, result.offset())
	if err != nil {
		return result, err
	}
	for rows.Next() {
		c, err := scanReview(rows)
		if err != nil {
			rows.Close()
			return result, err
		}
		result.Items = append(result.Items, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	// Preparing evidence involves further queries. Close the page rows first
	// and use the same snapshot so choices and tokens agree with the list.
	for i := range result.Items {
		if err = prepareReview(ctx, tx, &result.Items[i]); err != nil {
			return result, err
		}
	}
	return result, tx.Commit()
}
