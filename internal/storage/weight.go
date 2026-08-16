package storage

import (
	"context"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// WeightRepo persists weigh-ins.
type WeightRepo struct{ q Querier }

// NewWeightRepo builds a weight repository.
func NewWeightRepo(q Querier) *WeightRepo { return &WeightRepo{q: q} }

const weightColumns = `id, user_id, recorded_at, local_date, weight_kg, note`

// Insert records a weigh-in. local_date is supplied by the caller because it is
// derived from the user's timezone in Go, not by the database.
func (r *WeightRepo) Insert(ctx context.Context, w *domain.WeightLog) (*domain.WeightLog, error) {
	var out domain.WeightLog
	err := r.q.QueryRow(ctx, `
		INSERT INTO weight_logs (user_id, recorded_at, local_date, weight_kg, note)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING `+weightColumns,
		w.UserID, w.RecordedAt, w.LocalDate, w.WeightKg, w.Note,
	).Scan(&out.ID, &out.UserID, &out.RecordedAt, &out.LocalDate, &out.WeightKg, &out.Note)
	if err != nil {
		return nil, mapErr(err)
	}
	return &out, nil
}

// Latest returns the most recent weigh-in.
func (r *WeightRepo) Latest(ctx context.Context, userID int64) (*domain.WeightLog, error) {
	var w domain.WeightLog
	err := r.q.QueryRow(ctx, `
		SELECT `+weightColumns+`
		  FROM weight_logs
		 WHERE user_id = $1 AND deleted_at IS NULL
		 ORDER BY recorded_at DESC
		 LIMIT 1`, userID,
	).Scan(&w.ID, &w.UserID, &w.RecordedAt, &w.LocalDate, &w.WeightKg, &w.Note)
	if err != nil {
		return nil, mapErr(err)
	}
	return &w, nil
}

// SinceLocalDate lists weigh-ins from a local day onwards, oldest first.
func (r *WeightRepo) SinceLocalDate(ctx context.Context, userID int64, from time.Time) ([]*domain.WeightLog, error) {
	rows, err := r.q.Query(ctx, `
		SELECT `+weightColumns+`
		  FROM weight_logs
		 WHERE user_id = $1 AND local_date >= $2 AND deleted_at IS NULL
		 ORDER BY recorded_at ASC`, userID, from)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []*domain.WeightLog
	for rows.Next() {
		var w domain.WeightLog
		if err := rows.Scan(&w.ID, &w.UserID, &w.RecordedAt, &w.LocalDate, &w.WeightKg, &w.Note); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, &w)
	}
	return out, mapErr(rows.Err())
}

// SoftDelete marks a weigh-in as removed. Rows are never physically deleted, so
// an undo has something to point at and history stays auditable.
func (r *WeightRepo) SoftDelete(ctx context.Context, id, userID int64) error {
	tag, err := r.q.Exec(ctx, `
		UPDATE weight_logs SET deleted_at = NOW()
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL`, id, userID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
