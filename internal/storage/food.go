package storage

import (
	"context"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// FoodRepo persists food entries.
//
// An LLM estimate is written immediately as an unconfirmed row and only flipped
// to confirmed once the user accepts it. That costs one row for a discarded
// estimate but buys three things a purely in-memory confirmation cannot:
// callbacks carry a row id instead of macros that do not fit in Telegram's
// 64-byte callback payload, a restart mid-confirmation loses nothing, and the
// raw model response is retained for prompt debugging even when the user
// rejects the numbers.
type FoodRepo struct{ q Querier }

// NewFoodRepo builds a food repository.
func NewFoodRepo(q Querier) *FoodRepo { return &FoodRepo{q: q} }

const foodColumns = `id, user_id, recorded_at, local_date, meal_type, title, portion_g,
	calories, protein_g, carbs_g, fat_g, source, llm_confidence, llm_raw, photo_file_id, confirmed`

func (r *FoodRepo) scan(row interface{ Scan(...any) error }) (*domain.FoodLog, error) {
	var f domain.FoodLog
	var confidence *string
	if err := row.Scan(&f.ID, &f.UserID, &f.RecordedAt, &f.LocalDate, &f.MealType, &f.Title,
		&f.PortionG, &f.Calories, &f.ProteinG, &f.CarbsG, &f.FatG, &f.Source,
		&confidence, &f.LLMRaw, &f.PhotoFileID, &f.Confirmed); err != nil {
		return nil, mapErr(err)
	}
	if confidence != nil {
		c := domain.Confidence(*confidence)
		f.LLMConfidence = &c
	}
	return &f, nil
}

// Insert writes a food entry. Confirmed is set by the caller: manual entries
// arrive already confirmed, LLM estimates arrive pending.
func (r *FoodRepo) Insert(ctx context.Context, f *domain.FoodLog) (*domain.FoodLog, error) {
	var confidence *string
	if f.LLMConfidence != nil {
		s := string(*f.LLMConfidence)
		confidence = &s
	}
	row := r.q.QueryRow(ctx, `
		INSERT INTO meal_logs (user_id, recorded_at, local_date, meal_type, title, portion_g,
			calories, protein_g, carbs_g, fat_g, source, llm_confidence, llm_raw,
			photo_file_id, confirmed)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		RETURNING `+foodColumns,
		f.UserID, f.RecordedAt, f.LocalDate, string(f.MealType), f.Title, f.PortionG,
		f.Calories, f.ProteinG, f.CarbsG, f.FatG, string(f.Source), confidence, f.LLMRaw,
		f.PhotoFileID, f.Confirmed)
	return r.scan(row)
}

// ByID loads one entry belonging to the given user.
func (r *FoodRepo) ByID(ctx context.Context, id, userID int64) (*domain.FoodLog, error) {
	row := r.q.QueryRow(ctx, `
		SELECT `+foodColumns+`
		  FROM meal_logs
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL`, id, userID)
	return r.scan(row)
}

// UpdateEstimate overwrites the portion and macros of a pending entry, which is
// what the inline correction buttons drive.
func (r *FoodRepo) UpdateEstimate(ctx context.Context, id, userID int64,
	portionG float64, calories int, protein, carbs, fat float64,
) (*domain.FoodLog, error) {
	row := r.q.QueryRow(ctx, `
		UPDATE meal_logs
		   SET portion_g = $3, calories = $4, protein_g = $5, carbs_g = $6, fat_g = $7
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
		RETURNING `+foodColumns,
		id, userID, portionG, calories, protein, carbs, fat)
	return r.scan(row)
}

// SetMealType changes which slot the entry belongs to.
func (r *FoodRepo) SetMealType(ctx context.Context, id, userID int64, mt domain.MealType) (*domain.FoodLog, error) {
	row := r.q.QueryRow(ctx, `
		UPDATE meal_logs SET meal_type = $3
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
		RETURNING `+foodColumns, id, userID, string(mt))
	return r.scan(row)
}

// Confirm accepts a pending entry so it starts counting towards daily totals.
func (r *FoodRepo) Confirm(ctx context.Context, id, userID int64) (*domain.FoodLog, error) {
	row := r.q.QueryRow(ctx, `
		UPDATE meal_logs SET confirmed = TRUE
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
		RETURNING `+foodColumns, id, userID)
	return r.scan(row)
}

// SoftDelete discards an entry, confirmed or not.
func (r *FoodRepo) SoftDelete(ctx context.Context, id, userID int64) error {
	tag, err := r.q.Exec(ctx, `
		UPDATE meal_logs SET deleted_at = NOW()
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL`, id, userID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListDay returns the confirmed entries of one local day, oldest first. The day
// boundary is local_date, never a comparison against the timestamp.
func (r *FoodRepo) ListDay(ctx context.Context, userID int64, day time.Time) ([]*domain.FoodLog, error) {
	rows, err := r.q.Query(ctx, `
		SELECT `+foodColumns+`
		  FROM meal_logs
		 WHERE user_id = $1 AND local_date = $2 AND confirmed = TRUE AND deleted_at IS NULL
		 ORDER BY recorded_at ASC`, userID, day)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []*domain.FoodLog
	for rows.Next() {
		f, err := r.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, mapErr(rows.Err())
}

// DayTotals aggregates one local day.
func (r *FoodRepo) DayTotals(ctx context.Context, userID int64, day time.Time) (domain.DayTotals, error) {
	t := domain.DayTotals{Date: day}
	err := r.q.QueryRow(ctx, `
		SELECT COUNT(*),
		       COALESCE(SUM(calories), 0),
		       COALESCE(SUM(protein_g), 0),
		       COALESCE(SUM(carbs_g), 0),
		       COALESCE(SUM(fat_g), 0)
		  FROM meal_logs
		 WHERE user_id = $1 AND local_date = $2 AND confirmed = TRUE AND deleted_at IS NULL`,
		userID, day,
	).Scan(&t.Entries, &t.Calories, &t.Protein, &t.Carbs, &t.Fat)
	if err != nil {
		return t, mapErr(err)
	}
	return t, nil
}

// DailyTotalsSince returns one aggregate per local day, ordered by day. Grouping
// happens in SQL so the series is deterministic; the previous implementation
// ranged over a map and produced a scrambled x-axis.
func (r *FoodRepo) DailyTotalsSince(ctx context.Context, userID int64, from time.Time) ([]domain.DayTotals, error) {
	rows, err := r.q.Query(ctx, `
		SELECT local_date,
		       COUNT(*),
		       COALESCE(SUM(calories), 0),
		       COALESCE(SUM(protein_g), 0),
		       COALESCE(SUM(carbs_g), 0),
		       COALESCE(SUM(fat_g), 0)
		  FROM meal_logs
		 WHERE user_id = $1 AND local_date >= $2 AND confirmed = TRUE AND deleted_at IS NULL
		 GROUP BY local_date
		 ORDER BY local_date ASC`, userID, from)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.DayTotals
	for rows.Next() {
		var t domain.DayTotals
		if err := rows.Scan(&t.Date, &t.Entries, &t.Calories, &t.Protein, &t.Carbs, &t.Fat); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, t)
	}
	return out, mapErr(rows.Err())
}

// LatestConfirmed returns the newest confirmed entry, used by undo.
func (r *FoodRepo) LatestConfirmed(ctx context.Context, userID int64) (*domain.FoodLog, error) {
	row := r.q.QueryRow(ctx, `
		SELECT `+foodColumns+`
		  FROM meal_logs
		 WHERE user_id = $1 AND confirmed = TRUE AND deleted_at IS NULL
		 ORDER BY recorded_at DESC, id DESC
		 LIMIT 1`, userID)
	return r.scan(row)
}

// PurgeStalePending removes estimates the user never acted on, so an abandoned
// confirmation does not linger as a permanently pending row.
func (r *FoodRepo) PurgeStalePending(ctx context.Context, olderThan time.Duration) (int64, error) {
	tag, err := r.q.Exec(ctx, `
		UPDATE meal_logs SET deleted_at = NOW()
		 WHERE confirmed = FALSE AND deleted_at IS NULL
		   AND created_at < NOW() - make_interval(secs => $1)`, olderThan.Seconds())
	if err != nil {
		return 0, mapErr(err)
	}
	return tag.RowsAffected(), nil
}
