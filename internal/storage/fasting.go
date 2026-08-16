package storage

import (
	"context"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// FastingRepo persists fasting sessions. The "one active session" and
// "no overlapping sessions" rules are enforced by constraints in migration 003;
// this repository only translates their violations into sentinel errors.
type FastingRepo struct{ q Querier }

// NewFastingRepo builds a fasting repository.
func NewFastingRepo(q Querier) *FastingRepo { return &FastingRepo{q: q} }

const fastColumns = `id, user_id, started_at, ended_at, status, target_hours, local_date, notes`

// Start opens a session. A concurrent second call loses to the database rather
// than to a check-then-insert race in application code.
func (r *FastingRepo) Start(ctx context.Context, f *domain.FastSession) (*domain.FastSession, error) {
	var out domain.FastSession
	err := r.q.QueryRow(ctx, `
		INSERT INTO fasting_logs (user_id, started_at, status, target_hours, local_date, notes)
		VALUES ($1, $2, 'active', $3, $4, $5)
		RETURNING `+fastColumns,
		f.UserID, f.StartedAt, f.TargetHours, f.LocalDate, f.Notes,
	).Scan(&out.ID, &out.UserID, &out.StartedAt, &out.EndedAt, &out.Status,
		&out.TargetHours, &out.LocalDate, &out.Notes)
	if err != nil {
		return nil, mapErr(err)
	}
	return &out, nil
}

// Active returns the user's open session, or ErrNotFound.
func (r *FastingRepo) Active(ctx context.Context, userID int64) (*domain.FastSession, error) {
	var f domain.FastSession
	err := r.q.QueryRow(ctx, `
		SELECT `+fastColumns+`
		  FROM fasting_logs
		 WHERE user_id = $1 AND status = 'active' AND deleted_at IS NULL`, userID,
	).Scan(&f.ID, &f.UserID, &f.StartedAt, &f.EndedAt, &f.Status,
		&f.TargetHours, &f.LocalDate, &f.Notes)
	if err != nil {
		return nil, mapErr(err)
	}
	return &f, nil
}

// Finish closes the user's open session with the given status and end time.
func (r *FastingRepo) Finish(ctx context.Context, userID int64, endedAt time.Time, status domain.FastStatus) (*domain.FastSession, error) {
	var f domain.FastSession
	err := r.q.QueryRow(ctx, `
		UPDATE fasting_logs
		   SET ended_at = $2, status = $3
		 WHERE user_id = $1 AND status = 'active' AND deleted_at IS NULL
		RETURNING `+fastColumns,
		userID, endedAt, string(status),
	).Scan(&f.ID, &f.UserID, &f.StartedAt, &f.EndedAt, &f.Status,
		&f.TargetHours, &f.LocalDate, &f.Notes)
	if err != nil {
		return nil, mapErr(err)
	}
	return &f, nil
}

// SetTarget changes the goal of the open session.
func (r *FastingRepo) SetTarget(ctx context.Context, userID int64, hours float64) error {
	tag, err := r.q.Exec(ctx, `
		UPDATE fasting_logs SET target_hours = $2
		 WHERE user_id = $1 AND status = 'active' AND deleted_at IS NULL`, userID, hours)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CompletedSince lists finished sessions from a local day onwards. Abandoned
// sessions are excluded: the user never actually ended them, so counting them
// would inflate every average.
func (r *FastingRepo) CompletedSince(ctx context.Context, userID int64, from time.Time) ([]*domain.FastSession, error) {
	rows, err := r.q.Query(ctx, `
		SELECT `+fastColumns+`
		  FROM fasting_logs
		 WHERE user_id = $1 AND local_date >= $2
		   AND status = 'completed' AND deleted_at IS NULL
		 ORDER BY started_at ASC`, userID, from)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []*domain.FastSession
	for rows.Next() {
		var f domain.FastSession
		if err := rows.Scan(&f.ID, &f.UserID, &f.StartedAt, &f.EndedAt, &f.Status,
			&f.TargetHours, &f.LocalDate, &f.Notes); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, &f)
	}
	return out, mapErr(rows.Err())
}

// LatestClosed returns the most recently closed session, used by undo.
func (r *FastingRepo) LatestClosed(ctx context.Context, userID int64) (*domain.FastSession, error) {
	var f domain.FastSession
	err := r.q.QueryRow(ctx, `
		SELECT `+fastColumns+`
		  FROM fasting_logs
		 WHERE user_id = $1 AND status <> 'active' AND deleted_at IS NULL
		 ORDER BY ended_at DESC
		 LIMIT 1`, userID,
	).Scan(&f.ID, &f.UserID, &f.StartedAt, &f.EndedAt, &f.Status,
		&f.TargetHours, &f.LocalDate, &f.Notes)
	if err != nil {
		return nil, mapErr(err)
	}
	return &f, nil
}

// AbandonStale closes sessions that have been open longer than maxAge and
// returns them, so the caller can notify their owners. They are marked
// 'abandoned' rather than 'completed' precisely so statistics can skip them.
func (r *FastingRepo) AbandonStale(ctx context.Context, now time.Time, maxAge time.Duration) ([]*domain.FastSession, error) {
	cutoff := now.Add(-maxAge)
	// The end time is pinned to start+maxAge rather than to now: we do not know
	// when the user actually stopped, and dating it "now" would stretch the
	// session further every time the job runs late.
	rows, err := r.q.Query(ctx, `
		UPDATE fasting_logs
		   SET status = 'abandoned', ended_at = started_at + make_interval(secs => $2)
		 WHERE status = 'active' AND deleted_at IS NULL AND started_at < $1
		RETURNING `+fastColumns, cutoff, maxAge.Seconds())
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []*domain.FastSession
	for rows.Next() {
		var f domain.FastSession
		if err := rows.Scan(&f.ID, &f.UserID, &f.StartedAt, &f.EndedAt, &f.Status,
			&f.TargetHours, &f.LocalDate, &f.Notes); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, &f)
	}
	return out, mapErr(rows.Err())
}

// SoftDelete removes a session from view without dropping the row.
func (r *FastingRepo) SoftDelete(ctx context.Context, id, userID int64) error {
	tag, err := r.q.Exec(ctx, `
		UPDATE fasting_logs SET deleted_at = NOW()
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL`, id, userID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
