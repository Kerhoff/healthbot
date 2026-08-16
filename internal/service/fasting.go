package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/storage"
)

// FastingRepo is the persistence FastingService needs.
type FastingRepo interface {
	Start(ctx context.Context, f *domain.FastSession) (*domain.FastSession, error)
	Active(ctx context.Context, userID int64) (*domain.FastSession, error)
	Finish(ctx context.Context, userID int64, endedAt time.Time, status domain.FastStatus) (*domain.FastSession, error)
	SetTarget(ctx context.Context, userID int64, hours float64) error
	CompletedSince(ctx context.Context, userID int64, from time.Time) ([]*domain.FastSession, error)
	LatestClosed(ctx context.Context, userID int64) (*domain.FastSession, error)
	AbandonStale(ctx context.Context, now time.Time, maxAge time.Duration) ([]*domain.FastSession, error)
	SoftDelete(ctx context.Context, id, userID int64) error
}

// FastingService manages fasting sessions.
type FastingService struct {
	repo FastingRepo
	now  Clock
}

// NewFastingService builds a fasting service.
func NewFastingService(repo FastingRepo, now Clock) *FastingService {
	if now == nil {
		now = SystemClock
	}
	return &FastingService{repo: repo, now: now}
}

// Start opens a session with an optional target in hours, falling back to the
// user's default. Concurrency is not handled here on purpose: the insert either
// succeeds or the database rejects it, so two simultaneous taps cannot both
// win the way they could with a check-then-insert.
func (s *FastingService) Start(ctx context.Context, u *domain.User, targetHours *float64) (*domain.FastSession, error) {
	if targetHours == nil {
		targetHours = u.DefaultFastHours
	}
	if targetHours != nil && (*targetHours < 1 || *targetHours > 72) {
		return nil, fmt.Errorf("%w: target must be between 1 and 72 hours", ErrInvalidInput)
	}

	now := s.now()
	f, err := s.repo.Start(ctx, &domain.FastSession{
		UserID:      u.ID,
		StartedAt:   now,
		TargetHours: targetHours,
		LocalDate:   u.LocalDate(now),
	})
	switch {
	case errors.Is(err, storage.ErrActiveFastExists), errors.Is(err, storage.ErrOverlappingFast):
		return nil, ErrAlreadyFasting
	case err != nil:
		return nil, err
	}
	return f, nil
}

// Stop closes the open session.
func (s *FastingService) Stop(ctx context.Context, u *domain.User) (*domain.FastSession, error) {
	f, err := s.repo.Finish(ctx, u.ID, s.now(), domain.FastCompleted)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, ErrNotFasting
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}

// Status returns the open session, or ErrNotFasting.
func (s *FastingService) Status(ctx context.Context, u *domain.User) (*domain.FastSession, error) {
	f, err := s.repo.Active(ctx, u.ID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, ErrNotFasting
	}
	return f, err
}

// SetTarget changes the goal of the open session.
func (s *FastingService) SetTarget(ctx context.Context, u *domain.User, hours float64) error {
	if hours < 1 || hours > 72 {
		return fmt.Errorf("%w: target must be between 1 and 72 hours", ErrInvalidInput)
	}
	err := s.repo.SetTarget(ctx, u.ID, hours)
	if errors.Is(err, storage.ErrNotFound) {
		return ErrNotFasting
	}
	return err
}

// FastingSummary aggregates completed sessions over a period. Abandoned
// sessions are excluded by the repository: they represent a forgotten "stop"
// button, not a fast the user actually performed.
type FastingSummary struct {
	Count       int
	TotalHours  float64
	AvgHours    float64
	LongestHrs  float64
	GoalsMet    int
	GoalsSet    int
	SessionList []*domain.FastSession
}

// Summary computes fasting statistics for the last `days` local days.
func (s *FastingService) Summary(ctx context.Context, u *domain.User, days int) (FastingSummary, error) {
	from := u.LocalDate(s.now()).AddDate(0, 0, -(days - 1))
	sessions, err := s.repo.CompletedSince(ctx, u.ID, from)
	if err != nil {
		return FastingSummary{}, err
	}

	sum := FastingSummary{Count: len(sessions), SessionList: sessions}
	for _, f := range sessions {
		h := f.Elapsed(s.now()).Hours()
		sum.TotalHours += h
		if h > sum.LongestHrs {
			sum.LongestHrs = h
		}
		if f.TargetHours != nil {
			sum.GoalsSet++
			if h >= *f.TargetHours {
				sum.GoalsMet++
			}
		}
	}
	if sum.Count > 0 {
		sum.AvgHours = sum.TotalHours / float64(sum.Count)
	}
	return sum, nil
}

// AbandonStale closes sessions left open longer than maxAge, marking them
// abandoned so they never reach Summary.
func (s *FastingService) AbandonStale(ctx context.Context, maxAge time.Duration) ([]*domain.FastSession, error) {
	return s.repo.AbandonStale(ctx, s.now(), maxAge)
}

// Undo removes the most recently closed session.
func (s *FastingService) Undo(ctx context.Context, u *domain.User, id int64) error {
	return wrapNotFound(s.repo.SoftDelete(ctx, id, u.ID))
}

// LatestClosed returns the last finished session, for undo.
func (s *FastingService) LatestClosed(ctx context.Context, u *domain.User) (*domain.FastSession, error) {
	f, err := s.repo.LatestClosed(ctx, u.ID)
	return f, wrapNotFound(err)
}

func wrapNotFound(err error) error {
	if errors.Is(err, storage.ErrNotFound) {
		return ErrNotFound
	}
	return err
}
