package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
)

const defaultPageSize = 50
const maxPageSize = 200

type pageRequest struct {
	page int64
	size int
	legacy bool
}

type pageResult[T any] struct {
	Items []T `json:"items"`
	Page int64 `json:"page"`
	PageSize int `json:"page_size"`
	Total int64 `json:"total"`
	TotalPages int64 `json:"total_pages"`
}

// Unparameterized requests retain the old array response for API clients.
// The UI always requests pages explicitly.
func parsePage(r *http.Request, legacySize int) (pageRequest, error) {
	q := r.URL.Query()
	if !q.Has("page") && !q.Has("page_size") {
		return pageRequest{page: 1, size: legacySize, legacy: true}, nil
	}
	p := pageRequest{page: 1, size: defaultPageSize}
	if q.Has("page") {
		n, err := strconv.ParseInt(q.Get("page"), 10, 64)
		if err != nil || n < 1 {
			return p, errors.New("page must be a positive integer")
		}
		p.page = n
	}
	if q.Has("page_size") {
		n, err := strconv.Atoi(q.Get("page_size"))
		if err != nil || n < 1 || n > maxPageSize {
			return p, errors.New("page_size must be between 1 and 200")
		}
		p.size = n
	}
	return p, nil
}

// Clamp after counting so deleted or superseded records cannot strand the
// user on a nonexistent page. Multiplication is safe after the clamp.
func newPage[T any](p pageRequest, total int64) pageResult[T] {
	pages := total / int64(p.size)
	if total % int64(p.size) != 0 {
		pages++
	}
	if pages == 0 {
		pages = 1
	}
	if p.page > pages {
		p.page = pages
	}
	return pageResult[T]{Items: []T{}, Page: p.page, PageSize: p.size, Total: total, TotalPages: pages}
}

func (p pageResult[T]) offset() int64 {
	return (p.Page - 1) * int64(p.PageSize)
}

func writePage[T any](w http.ResponseWriter, request pageRequest, page pageResult[T]) {
	if request.legacy {
		writeJSON(w, http.StatusOK, page.Items)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

const dogSearchFilter = ` FROM dogs d WHERE $1='' OR norm LIKE '%'||$1||'%' OR EXISTS(SELECT 1 FROM registrations r WHERE r.dog_id=d.id AND r.number LIKE '%'||$1||'%')`

func listDogs(ctx context.Context, db *sql.DB, term string, p pageRequest) (pageResult[Dog], error) {
	var result pageResult[Dog]
	// Count and rows must refer to the same snapshot during indexing.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	term = normalize(term)
	var total int64
	if err = tx.QueryRowContext(ctx, "SELECT count(*)"+dogSearchFilter, term).Scan(&total); err != nil {
		return result, err
	}
	result = newPage[Dog](p, total)
	rows, err := tx.QueryContext(ctx, "SELECT "+dogCols+dogSearchFilter+" ORDER BY name,id LIMIT $2 OFFSET $3", term, result.PageSize, result.offset())
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanDog(rows)
		if err != nil {
			return result, err
		}
		result.Items = append(result.Items, d)
	}
	if err = rows.Err(); err != nil {
		return result, err
	}
	if err = rows.Close(); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

// Keep the existing queue scope (current runs only) and priority ordering.
const jobPageFrom = ` FROM jobs j JOIN dogs d ON d.id=j.dog_id JOIN roots r ON r.dog_id=j.root_id AND r.run=j.run JOIN dogs rd ON rd.id=r.dog_id`

func listJobs(ctx context.Context, db *sql.DB, p pageRequest) (pageResult[Job], error) {
	var result pageResult[Job]
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var total int64
	if err = tx.QueryRowContext(ctx, "SELECT count(*)"+jobPageFrom).Scan(&total); err != nil {
		return result, err
	}
	result = newPage[Job](p, total)
	rows, err := tx.QueryContext(ctx, `SELECT j.id,j.root_id,j.run,j.dog_id,j.direction,j.depth,j.state,j.attempts,j.error,d.name,rd.name`+jobPageFrom+` ORDER BY CASE j.state WHEN 'running' THEN 0 WHEN 'queued' THEN 1 WHEN 'paused' THEN 2 WHEN 'failed' THEN 3 WHEN 'cancelled' THEN 4 ELSE 5 END,j.updated_at DESC,j.id DESC LIMIT $1 OFFSET $2`, result.PageSize, result.offset())
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var j Job
		if err = rows.Scan(&j.ID, &j.RootID, &j.Run, &j.DogID, &j.Direction, &j.Depth, &j.State, &j.Attempts, &j.Error, &j.Name, &j.RootName); err != nil {
			return result, err
		}
		result.Items = append(result.Items, j)
	}
	if err = rows.Err(); err != nil {
		return result, err
	}
	if err = rows.Close(); err != nil {
		return result, err
	}
	return result, tx.Commit()
}
