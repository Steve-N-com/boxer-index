package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const sourceRequestTimeout = 30 * time.Second

type sourcePacing struct{ Min, Max time.Duration }

func parseSourcePacing(minText, maxText string) (sourcePacing, error) {
	p := sourcePacing{10 * time.Second, 20 * time.Second}
	var err error
	if minText != "" {
		p.Min, err = time.ParseDuration(minText)
		if err != nil {
			return p, fmt.Errorf("SOURCE_API_MIN_DELAY: %w", err)
		}
	}
	if maxText != "" {
		p.Max, err = time.ParseDuration(maxText)
		if err != nil {
			return p, fmt.Errorf("SOURCE_API_MAX_DELAY: %w", err)
		}
	}
	if p.Min < 5*time.Second || p.Max < p.Min || p.Max > time.Minute {
		return p, errors.New("source delay must satisfy 5s <= SOURCE_API_MIN_DELAY <= SOURCE_API_MAX_DELAY <= 60s")
	}
	return p, nil
}

func (p sourcePacing) gap() time.Duration {
	if p.Max <= p.Min {
		return p.Min
	}
	return p.Min + time.Duration(rand.Int64N(int64(p.Max-p.Min)+1))
}

// retryAfter accepts both HTTP forms. Do not truncate a server's long cooldown.
func retryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "-") || value == "" {
		return 0
	}
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		const maxDuration = time.Duration(1<<63 - 1)
		if seconds > uint64(maxDuration/time.Second) {
			return maxDuration
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil && when.After(now) {
		return when.Sub(now)
	}
	return 0
}

// Transient errors slow the whole adapter, not only the failing dog. Access
// denial is treated more conservatively; never try to bypass a server refusal.
func sourceBackoff(previous, status int, retry time.Duration) (int, time.Duration) {
	failures := min(previous+1, 6)
	delay := min(time.Minute*time.Duration(1<<uint(failures-1)), 30*time.Minute)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		delay = max(delay, time.Hour)
	}
	return failures, max(delay, retry)
}

type sourceDeferred struct{ Until time.Time }

func (e *sourceDeferred) Error() string {
	return "online source cooling down until " + e.Until.UTC().Format(time.RFC3339)
}

type sourceReservation struct {
	revision int64
	failures int
}

// Production uses PostgreSQL. The in-memory implementation is for isolated
// connector tests; each connector copy shares the same gate pointer.
type sourceGate struct {
	DB       *sql.DB
	ID       int
	Pacing   sourcePacing
	mu       sync.Mutex
	next     time.Time
	revision int64
	failures int
}

func (g *sourceGate) reserve(ctx context.Context) (sourceReservation, time.Time, time.Duration, error) {
	var r sourceReservation
	// Reserve enough time for a complete HTTP request plus the maximum gap.
	// If the process crashes, another worker cannot immediately hit the server.
	hold := sourceRequestTimeout + g.Pacing.Max + 5*time.Second
	if g.DB != nil {
		err := g.DB.QueryRowContext(ctx, `UPDATE source_request_gate SET next_request_at=clock_timestamp()+($1::bigint*interval '1 millisecond'),revision=revision+1 WHERE id=$2 AND next_request_at<=clock_timestamp() RETURNING revision,failures`, hold.Milliseconds(), max(g.ID, 1)).Scan(&r.revision, &r.failures)
		if err == nil {
			return r, time.Time{}, 0, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return r, time.Time{}, 0, err
		}
		var until, dbNow time.Time
		err = g.DB.QueryRowContext(ctx, `SELECT next_request_at, clock_timestamp() FROM source_request_gate WHERE id=$1`, max(g.ID, 1)).Scan(&until, &dbNow)
		return r, until, until.Sub(dbNow), err
	}
	if err := ctx.Err(); err != nil {
		return r, time.Time{}, 0, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if g.next.After(now) {
		return r, g.next, g.next.Sub(now), nil
	}
	g.revision++
	g.next = now.Add(hold)
	return sourceReservation{g.revision, g.failures}, time.Time{}, 0, nil
}

func (g *sourceGate) acquire(ctx context.Context) (sourceReservation, error) {
	for {
		if err := ctx.Err(); err != nil {
			return sourceReservation{}, err
		}
		r, until, wait, err := g.reserve(ctx)
		if err != nil {
			return r, err
		}
		if until.IsZero() {
			logger(ctx).Debug("source gate acquired","gate_id",max(g.ID,1),"previous_failures",r.failures)
			return r, nil
		}
		if wait <= 0 {
			continue
		}
		// Sleep for a normal inter-request gap, but requeue a job rather than
		// occupying its lease during a long Retry-After or another worker's lease.
		if wait > g.Pacing.Max+time.Second {
			logger(ctx).Warn("source gate cooldown active","gate_id",max(g.ID,1),"resume_at",until,"wait",wait)
			return r, &sourceDeferred{until}
		}
		logger(ctx).Debug("waiting for source request gap","gate_id",max(g.ID,1),"wait",wait)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return r, ctx.Err()
		case <-timer.C:
		}
	}
}

func (g *sourceGate) finish(ctx context.Context, r sourceReservation, delay time.Duration, failures int) error {
	delay = max(delay, g.Pacing.gap())
	if failures > 0 {logger(ctx).Warn("source backoff scheduled","gate_id",max(g.ID,1),"delay",delay,"failures",failures)}else{logger(ctx).Info("source request gap scheduled","gate_id",max(g.ID,1),"delay",delay)}
	if g.DB != nil {
		// Compare revision to ensure an expired reservation cannot release a
		// newer worker's reservation. Round up to avoid shortening the cooldown.
		ms := delay.Milliseconds()
		if delay%time.Millisecond != 0 {
			ms++
		}
		result, err := g.DB.ExecContext(ctx, `UPDATE source_request_gate SET next_request_at=clock_timestamp()+($1::bigint*interval '1 millisecond'),failures=$2 WHERE id=$4 AND revision=$3`, ms, failures, r.revision, max(g.ID, 1))
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("source request reservation expired")
		}
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.revision != r.revision {
		return errors.New("source request reservation expired")
	}
	g.next = time.Now().Add(delay)
	g.failures = failures
	return nil
}
