package storage

import (
	"context"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// UserRepo persists bot users. Every other table's user_id is this table's id,
// never a Telegram id.
type UserRepo struct{ q Querier }

// NewUserRepo builds a user repository over the given querier.
func NewUserRepo(q Querier) *UserRepo { return &UserRepo{q: q} }

const userColumns = `id, telegram_id, timezone, daily_calorie_limit, default_fast_hours, created_at`

// EnsureUser returns the user row for a Telegram id, creating it on first
// contact. Called from middleware before any handler runs, which is what keeps
// the foreign keys on every log table satisfiable.
func (r *UserRepo) EnsureUser(ctx context.Context, telegramID int64, defaultTZ string) (*domain.User, error) {
	var u domain.User
	err := r.q.QueryRow(ctx, `
		INSERT INTO users (telegram_id, timezone)
		VALUES ($1, $2)
		ON CONFLICT (telegram_id) DO UPDATE SET telegram_id = EXCLUDED.telegram_id
		RETURNING `+userColumns,
		telegramID, defaultTZ,
	).Scan(&u.ID, &u.TelegramID, &u.Timezone, &u.DailyCalorieLimit, &u.DefaultFastHours, &u.CreatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	resolveLocation(&u)
	return &u, nil
}

// ByID loads a user by internal id.
func (r *UserRepo) ByID(ctx context.Context, id int64) (*domain.User, error) {
	var u domain.User
	err := r.q.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, id).
		Scan(&u.ID, &u.TelegramID, &u.Timezone, &u.DailyCalorieLimit, &u.DefaultFastHours, &u.CreatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	resolveLocation(&u)
	return &u, nil
}

// All lists every user, for the scheduler to iterate over.
func (r *UserRepo) All(ctx context.Context) ([]*domain.User, error) {
	rows, err := r.q.Query(ctx, `SELECT `+userColumns+` FROM users ORDER BY id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []*domain.User
	for rows.Next() {
		var u domain.User
		if err := rows.Scan(&u.ID, &u.TelegramID, &u.Timezone, &u.DailyCalorieLimit,
			&u.DefaultFastHours, &u.CreatedAt); err != nil {
			return nil, mapErr(err)
		}
		resolveLocation(&u)
		out = append(out, &u)
	}
	return out, mapErr(rows.Err())
}

// SetTimezone updates the zone that all local-day arithmetic is based on.
func (r *UserRepo) SetTimezone(ctx context.Context, userID int64, tz string) error {
	_, err := r.q.Exec(ctx,
		`UPDATE users SET timezone = $2, updated_at = NOW() WHERE id = $1`, userID, tz)
	return mapErr(err)
}

// SetCalorieLimit sets or clears the daily calorie budget.
func (r *UserRepo) SetCalorieLimit(ctx context.Context, userID int64, limit *int) error {
	_, err := r.q.Exec(ctx,
		`UPDATE users SET daily_calorie_limit = $2, updated_at = NOW() WHERE id = $1`, userID, limit)
	return mapErr(err)
}

// SetDefaultFastHours sets the target used when a fast is started without one.
func (r *UserRepo) SetDefaultFastHours(ctx context.Context, userID int64, hours *float64) error {
	_, err := r.q.Exec(ctx,
		`UPDATE users SET default_fast_hours = $2, updated_at = NOW() WHERE id = $1`, userID, hours)
	return mapErr(err)
}

// resolveLocation turns the stored IANA name into a *time.Location once, so
// callers never have to handle a load failure mid-request.
func resolveLocation(u *domain.User) {
	loc, err := time.LoadLocation(u.Timezone)
	if err != nil {
		loc = time.UTC
	}
	u.Location = loc
}

// BotStateRepo persists the Telegram polling cursor.
type BotStateRepo struct{ q Querier }

// NewBotStateRepo builds a bot-state repository.
func NewBotStateRepo(q Querier) *BotStateRepo { return &BotStateRepo{q: q} }

// LastUpdateID returns the highest update id already processed.
func (r *BotStateRepo) LastUpdateID(ctx context.Context) (int64, error) {
	var id int64
	err := r.q.QueryRow(ctx, `SELECT last_update_id FROM bot_state WHERE id = 1`).Scan(&id)
	if err != nil {
		return 0, mapErr(err)
	}
	return id, nil
}

// SetLastUpdateID advances the cursor. It never moves backwards, so an
// out-of-order write cannot cause an already-handled update to be replayed.
func (r *BotStateRepo) SetLastUpdateID(ctx context.Context, id int64) error {
	_, err := r.q.Exec(ctx, `
		UPDATE bot_state
		   SET last_update_id = GREATEST(last_update_id, $1), updated_at = NOW()
		 WHERE id = 1`, id)
	return mapErr(err)
}
