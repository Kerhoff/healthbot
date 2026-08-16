// Package service holds the business logic. Nothing in here knows about
// Telegram: handlers translate between chat updates and these calls.
package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// Errors the handler layer branches on.
var (
	// ErrAlreadyFasting means the user has an open session already.
	ErrAlreadyFasting = errors.New("already fasting")
	// ErrNotFasting means there is no open session to act on.
	ErrNotFasting = errors.New("not currently fasting")
	// ErrNothingToUndo means the user has no recent entry to remove.
	ErrNothingToUndo = errors.New("nothing to undo")
	// ErrNotFound means the referenced entry does not exist any more.
	ErrNotFound = errors.New("not found")
	// ErrInvalidInput means the user supplied a value outside the accepted range.
	ErrInvalidInput = errors.New("invalid input")
	// ErrRateLimited means the user has spent their LLM budget for now.
	ErrRateLimited = errors.New("rate limited")
	// ErrEstimationUnavailable means the model could not be reached. Callers
	// fall back to manual entry rather than dropping the update.
	ErrEstimationUnavailable = errors.New("estimation unavailable")
)

// Clock supplies the current time. Injected so tests do not depend on the
// wall clock, and so "today" is evaluated once per request.
type Clock func() time.Time

// SystemClock is the default clock.
func SystemClock() time.Time { return time.Now() }

// RateLimiter bounds how often one user may trigger an LLM call. It is applied
// on top of the allowlist, not instead of it: an allowed user is still not
// entitled to spend the API budget without limit.
type RateLimiter struct {
	mu      sync.Mutex
	buckets map[int64]*bucket
	// rate is tokens replenished per second.
	rate  float64
	burst float64
	now   Clock
}

type bucket struct {
	tokens float64
	last   time.Time
}

// NewRateLimiter builds a token-bucket limiter allowing perHour calls with a
// burst allowance of burst.
func NewRateLimiter(perHour, burst int, now Clock) *RateLimiter {
	if now == nil {
		now = SystemClock
	}
	return &RateLimiter{
		buckets: map[int64]*bucket{},
		rate:    float64(perHour) / 3600,
		burst:   float64(burst),
		now:     now,
	}
}

// Allow consumes one token for a user. When it returns false, the second result
// is how long to wait before the next call would succeed.
func (l *RateLimiter) Allow(userID int64) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	b, ok := l.buckets[userID]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[userID] = b
	}

	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens = minFloat(l.burst, b.tokens+elapsed*l.rate)
		b.last = now
	}

	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1-b.tokens)/l.rate*float64(time.Second)) * 1
	return false, wait
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// Nutritionist estimates macros. The interface is declared here, in the
// consumer, and satisfied by *llm.Client.
type Nutritionist interface {
	Available() bool
	EstimateFromText(ctx context.Context, description string) (*domain.Estimate, error)
	EstimateFromImage(ctx context.Context, jpeg []byte, caption string) (*domain.Estimate, error)
}
