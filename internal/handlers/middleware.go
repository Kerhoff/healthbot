package handlers

import (
	"context"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/kerhoff/healthbot/internal/domain"
)

type ctxKey string

const (
	keyUser    ctxKey = "healthbot.user"
	keyContext ctxKey = "healthbot.ctx"
)

// UserStore creates or loads the user behind an update.
type UserStore interface {
	EnsureUser(ctx context.Context, telegramID int64, defaultTZ string) (*domain.User, error)
}

// UpdateCursor persists the highest processed update id.
type UpdateCursor interface {
	LastUpdateID(ctx context.Context) (int64, error)
	SetLastUpdateID(ctx context.Context, id int64) error
}

// userFrom returns the user attached by the EnsureUser middleware. Handlers run
// only behind that middleware, so the value is always present.
func userFrom(c tele.Context) *domain.User {
	u, _ := c.Get(string(keyUser)).(*domain.User)
	return u
}

// reqCtx returns the request-scoped context attached by WithContext.
func reqCtx(c tele.Context) context.Context {
	if ctx, ok := c.Get(string(keyContext)).(context.Context); ok && ctx != nil {
		return ctx
	}
	return context.Background()
}

// WithContext gives every update a context derived from the bot's lifetime, so
// a shutdown cancels in-flight database and model calls instead of waiting.
func WithContext(base context.Context, timeout time.Duration) tele.MiddlewareFunc {
	return func(next tele.HandlerFunc) tele.HandlerFunc {
		return func(c tele.Context) error {
			ctx, cancel := context.WithTimeout(base, timeout)
			defer cancel()
			c.Set(string(keyContext), ctx)
			return next(c)
		}
	}
}

// Recover keeps one panicking handler from taking the process down.
func Recover(log *slog.Logger) tele.MiddlewareFunc {
	return func(next tele.HandlerFunc) tele.HandlerFunc {
		return func(c tele.Context) (err error) {
			defer func() {
				if r := recover(); r != nil {
					log.Error("handler panicked",
						"panic", r,
						"update_id", c.Update().ID,
						"stack", string(debug.Stack()))
					_ = c.Send("Something went wrong on my side. Please try again.")
				}
			}()
			return next(c)
		}
	}
}

// Allowlist rejects updates from anyone not explicitly permitted.
//
// This must be the first middleware in the chain that touches an update: every
// downstream step — user creation, and above all any call that spends the
// OpenAI key — has to be unreachable for an unknown sender.
func Allowlist(ids []int64, log *slog.Logger) tele.MiddlewareFunc {
	allowed := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		allowed[id] = struct{}{}
	}
	return func(next tele.HandlerFunc) tele.HandlerFunc {
		return func(c tele.Context) error {
			sender := c.Sender()
			if sender == nil {
				return nil
			}
			if _, ok := allowed[sender.ID]; !ok {
				log.Warn("rejected update from a sender outside the allowlist",
					"telegram_id", sender.ID, "update_id", c.Update().ID)
				// Answer once so the sender is not left staring at silence, but
				// do nothing else: no user row, no model call, no state.
				return c.Send("⛔ This bot is private.")
			}
			return next(c)
		}
	}
}

// Deduplicator drops updates Telegram re-delivers after a restart.
//
// Long polling only acknowledges an update by requesting the next offset, so a
// crash between receiving and acknowledging makes Telegram send it again. The
// cursor is persisted before the handler runs rather than after: replaying a
// meal or a weigh-in silently corrupts the log, whereas losing an update the
// user can simply retype does not.
type Deduplicator struct {
	mu   sync.Mutex
	last int64
	repo UpdateCursor
	log  *slog.Logger
}

// NewDeduplicator loads the stored cursor and builds the middleware.
func NewDeduplicator(ctx context.Context, repo UpdateCursor, log *slog.Logger) (*Deduplicator, error) {
	last, err := repo.LastUpdateID(ctx)
	if err != nil {
		return nil, err
	}
	return &Deduplicator{last: last, repo: repo, log: log}, nil
}

// LastUpdateID is the cursor to resume polling from.
func (d *Deduplicator) LastUpdateID() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last
}

// Middleware returns the deduplication middleware.
func (d *Deduplicator) Middleware() tele.MiddlewareFunc {
	return func(next tele.HandlerFunc) tele.HandlerFunc {
		return func(c tele.Context) error {
			id := int64(c.Update().ID)

			d.mu.Lock()
			if id <= d.last {
				d.mu.Unlock()
				d.log.Info("dropped a re-delivered update", "update_id", id)
				return nil
			}
			d.last = id
			d.mu.Unlock()

			if err := d.repo.SetLastUpdateID(reqCtx(c), id); err != nil {
				// Losing the cursor write only risks re-processing after a
				// crash; it is not a reason to drop the update in front of us.
				d.log.Warn("could not persist the update cursor", "update_id", id, "error", err)
			}
			return next(c)
		}
	}
}

// EnsureUser attaches the user row to the context, creating it on first
// contact.
//
// Without this, every write failed: the log tables reference users(id), and the
// previous code passed the Telegram id straight through, so every insert hit a
// foreign key violation.
func EnsureUser(store UserStore, defaultTZ string, log *slog.Logger) tele.MiddlewareFunc {
	return func(next tele.HandlerFunc) tele.HandlerFunc {
		return func(c tele.Context) error {
			sender := c.Sender()
			if sender == nil {
				return nil
			}
			u, err := store.EnsureUser(reqCtx(c), sender.ID, defaultTZ)
			if err != nil {
				log.Error("could not load the user", "telegram_id", sender.ID, "error", err)
				return c.Send("The database is unavailable right now. Please try again shortly.")
			}
			c.Set(string(keyUser), u)
			return next(c)
		}
	}
}
