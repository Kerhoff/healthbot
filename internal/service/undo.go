package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// UndoKind identifies what an undo removed.
type UndoKind string

// The kinds of entry an undo can remove.
const (
	UndoWeight UndoKind = "weight"
	UndoFood   UndoKind = "food"
	UndoFast   UndoKind = "fast"
)

// UndoResult describes what was removed.
type UndoResult struct {
	Kind UndoKind
	// Summary is a short human description of the removed entry.
	Summary string
	At      time.Time
}

// UndoService removes the user's most recent entry across all trackers.
//
// It needs no dedicated "last action" table: every entry is soft-deleted rather
// than dropped, so the newest surviving row of each kind is exactly what an
// undo should target.
type UndoService struct {
	weight  *WeightService
	food    *FoodService
	fasting *FastingService
}

// NewUndoService builds an undo service.
func NewUndoService(weight *WeightService, food *FoodService, fasting *FastingService) *UndoService {
	return &UndoService{weight: weight, food: food, fasting: fasting}
}

// UndoLast removes whichever of the user's entries is most recent.
func (s *UndoService) UndoLast(ctx context.Context, u *domain.User) (UndoResult, error) {
	var best UndoResult
	var undo func() error

	if w, err := s.weight.Latest(ctx, u); err == nil {
		best = UndoResult{
			Kind:    UndoWeight,
			Summary: fmt.Sprintf("weight %.1f kg", w.WeightKg),
			At:      w.RecordedAt,
		}
		id := w.ID
		undo = func() error { return s.weight.Undo(ctx, u, id) }
	} else if !errors.Is(err, ErrNotFound) {
		return UndoResult{}, err
	}

	if f, err := s.food.LatestConfirmed(ctx, u); err == nil {
		if undo == nil || f.RecordedAt.After(best.At) {
			best = UndoResult{
				Kind:    UndoFood,
				Summary: fmt.Sprintf("%s, %d kcal", f.Name(), f.Kcal()),
				At:      f.RecordedAt,
			}
			id := f.ID
			undo = func() error { return s.food.Discard(ctx, u, id) }
		}
	} else if !errors.Is(err, ErrNotFound) {
		return UndoResult{}, err
	}

	if fast, err := s.fasting.LatestClosed(ctx, u); err == nil && fast.EndedAt != nil {
		if undo == nil || fast.EndedAt.After(best.At) {
			best = UndoResult{
				Kind:    UndoFast,
				Summary: fmt.Sprintf("fast of %s", domain.FormatDuration(fast.Elapsed(*fast.EndedAt))),
				At:      *fast.EndedAt,
			}
			id := fast.ID
			undo = func() error { return s.fasting.Undo(ctx, u, id) }
		}
	} else if err != nil && !errors.Is(err, ErrNotFound) {
		return UndoResult{}, err
	}

	if undo == nil {
		return UndoResult{}, ErrNothingToUndo
	}
	if err := undo(); err != nil {
		return UndoResult{}, err
	}
	return best, nil
}
