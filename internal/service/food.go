package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// Portion bounds mirror the meal_logs_portion_positive constraint.
const (
	MinPortionG = 1.0
	MaxPortionG = 5000.0
)

// FoodRepo is the persistence FoodService needs.
type FoodRepo interface {
	Insert(ctx context.Context, f *domain.FoodLog) (*domain.FoodLog, error)
	ByID(ctx context.Context, id, userID int64) (*domain.FoodLog, error)
	UpdateEstimate(ctx context.Context, id, userID int64, portionG float64,
		calories int, protein, carbs, fat float64) (*domain.FoodLog, error)
	SetMealType(ctx context.Context, id, userID int64, mt domain.MealType) (*domain.FoodLog, error)
	Confirm(ctx context.Context, id, userID int64) (*domain.FoodLog, error)
	SoftDelete(ctx context.Context, id, userID int64) error
	ListDay(ctx context.Context, userID int64, day time.Time) ([]*domain.FoodLog, error)
	DayTotals(ctx context.Context, userID int64, day time.Time) (domain.DayTotals, error)
	DailyTotalsSince(ctx context.Context, userID int64, from time.Time) ([]domain.DayTotals, error)
	LatestConfirmed(ctx context.Context, userID int64) (*domain.FoodLog, error)
	PurgeStalePending(ctx context.Context, olderThan time.Duration) (int64, error)
}

// FoodService records food entries and estimates their macros.
type FoodService struct {
	repo    FoodRepo
	llm     Nutritionist
	limiter *RateLimiter
	now     Clock
}

// NewFoodService builds a food service. llm may be nil, in which case only
// manual entry is offered.
func NewFoodService(repo FoodRepo, nutritionist Nutritionist, limiter *RateLimiter, now Clock) *FoodService {
	if now == nil {
		now = SystemClock
	}
	return &FoodService{repo: repo, llm: nutritionist, limiter: limiter, now: now}
}

// EstimationAvailable reports whether LLM estimation can be offered.
func (s *FoodService) EstimationAvailable() bool {
	return s.llm != nil && s.llm.Available()
}

// EstimateFromText turns a free-text description into a pending entry awaiting
// the user's confirmation.
func (s *FoodService) EstimateFromText(ctx context.Context, u *domain.User, description string) (*domain.FoodLog, error) {
	description = strings.TrimSpace(description)
	if description == "" {
		return nil, fmt.Errorf("%w: describe what you ate", ErrInvalidInput)
	}
	if err := s.checkEstimationAllowed(u); err != nil {
		return nil, err
	}

	est, err := s.llm.EstimateFromText(ctx, description)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEstimationUnavailable, err)
	}
	return s.storeEstimate(ctx, u, est, domain.SourceLLMText, nil)
}

// EstimateFromPhoto turns a photo into a pending entry. The caller downloads
// the image; this layer never talks to Telegram.
func (s *FoodService) EstimateFromPhoto(ctx context.Context, u *domain.User, jpeg []byte,
	caption, fileID string,
) (*domain.FoodLog, error) {
	if len(jpeg) == 0 {
		return nil, fmt.Errorf("%w: empty image", ErrInvalidInput)
	}
	if err := s.checkEstimationAllowed(u); err != nil {
		return nil, err
	}

	est, err := s.llm.EstimateFromImage(ctx, jpeg, caption)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEstimationUnavailable, err)
	}
	var photoID *string
	if fileID != "" {
		photoID = &fileID
	}
	return s.storeEstimate(ctx, u, est, domain.SourceLLMVision, photoID)
}

// checkEstimationAllowed applies availability and the per-user rate limit. The
// limit is deliberately separate from the allowlist: being allowed to use the
// bot is not the same as being allowed to spend unlimited API budget.
func (s *FoodService) checkEstimationAllowed(u *domain.User) error {
	if !s.EstimationAvailable() {
		return ErrEstimationUnavailable
	}
	if s.limiter != nil {
		if ok, wait := s.limiter.Allow(u.ID); !ok {
			return fmt.Errorf("%w: try again in %s", ErrRateLimited, domain.FormatDuration(wait))
		}
	}
	return nil
}

func (s *FoodService) storeEstimate(ctx context.Context, u *domain.User, est *domain.Estimate,
	source domain.FoodSource, photoID *string,
) (*domain.FoodLog, error) {
	now := s.now()
	confidence := est.Confidence
	title := est.Title

	protein, carbs, fat := est.ProteinG, est.CarbsG, est.FatG
	calories := est.Calories

	return s.repo.Insert(ctx, &domain.FoodLog{
		UserID:        u.ID,
		RecordedAt:    now,
		LocalDate:     u.LocalDate(now),
		MealType:      domain.MealTypeForHour(now.In(u.Loc()).Hour()),
		Title:         &title,
		PortionG:      est.PortionG,
		Calories:      &calories,
		ProteinG:      &protein,
		CarbsG:        &carbs,
		FatG:          &fat,
		Source:        source,
		LLMConfidence: &confidence,
		LLMRaw:        est.Raw,
		PhotoFileID:   photoID,
		// Pending until the user confirms. The row exists now so the callback
		// can reference it by id and so the raw response survives a restart.
		Confirmed: false,
	})
}

// ManualEntry is a hand-typed food entry.
type ManualEntry struct {
	Title    string
	MealType domain.MealType
	PortionG float64
	Calories int
	ProteinG float64
	CarbsG   float64
	FatG     float64
}

// LogManual records an entry the user typed themselves. It is confirmed
// immediately: there is nothing to review.
func (s *FoodService) LogManual(ctx context.Context, u *domain.User, in ManualEntry) (*domain.FoodLog, error) {
	if in.PortionG < MinPortionG || in.PortionG > MaxPortionG {
		return nil, fmt.Errorf("%w: portion must be between %.0f and %.0f g",
			ErrInvalidInput, MinPortionG, MaxPortionG)
	}
	if in.Calories < 0 || in.Calories > 20000 {
		return nil, fmt.Errorf("%w: calories out of range", ErrInvalidInput)
	}
	if !in.MealType.Valid() {
		now := s.now()
		in.MealType = domain.MealTypeForHour(now.In(u.Loc()).Hour())
	}

	now := s.now()
	title := strings.TrimSpace(in.Title)
	var titlePtr *string
	if title != "" {
		titlePtr = &title
	}
	calories, protein, carbs, fat := in.Calories, in.ProteinG, in.CarbsG, in.FatG

	return s.repo.Insert(ctx, &domain.FoodLog{
		UserID:     u.ID,
		RecordedAt: now,
		LocalDate:  u.LocalDate(now),
		MealType:   in.MealType,
		Title:      titlePtr,
		PortionG:   in.PortionG,
		Calories:   &calories,
		ProteinG:   &protein,
		CarbsG:     &carbs,
		FatG:       &fat,
		Source:     domain.SourceManual,
		// A hand-typed entry has no model confidence to report; the CHECK
		// constraint meal_logs_confidence_requires_llm enforces that pairing.
		LLMConfidence: nil,
		Confirmed:     true,
	})
}

// Pending returns an entry awaiting confirmation.
func (s *FoodService) Pending(ctx context.Context, u *domain.User, id int64) (*domain.FoodLog, error) {
	f, err := s.repo.ByID(ctx, id, u.ID)
	return f, wrapNotFound(err)
}

// AdjustPortion rescales the estimate to a new portion size. This is only
// possible because macros are stored against PortionG rather than as an opaque
// total.
func (s *FoodService) AdjustPortion(ctx context.Context, u *domain.User, id int64, portionG float64) (*domain.FoodLog, error) {
	if portionG < MinPortionG || portionG > MaxPortionG {
		return nil, fmt.Errorf("%w: portion must be between %.0f and %.0f g",
			ErrInvalidInput, MinPortionG, MaxPortionG)
	}
	f, err := s.repo.ByID(ctx, id, u.ID)
	if err != nil {
		return nil, wrapNotFound(err)
	}
	calories, protein, carbs, fat := f.Rescale(portionG)
	out, err := s.repo.UpdateEstimate(ctx, id, u.ID, portionG, calories, protein, carbs, fat)
	return out, wrapNotFound(err)
}

// ScalePortion multiplies the current portion by a factor, which is what the
// inline "−10% / +10%" buttons use.
func (s *FoodService) ScalePortion(ctx context.Context, u *domain.User, id int64, factor float64) (*domain.FoodLog, error) {
	f, err := s.repo.ByID(ctx, id, u.ID)
	if err != nil {
		return nil, wrapNotFound(err)
	}
	target := f.PortionG * factor
	if target < MinPortionG {
		target = MinPortionG
	}
	if target > MaxPortionG {
		target = MaxPortionG
	}
	return s.AdjustPortion(ctx, u, id, target)
}

// SetMealType moves an entry to a different slot.
func (s *FoodService) SetMealType(ctx context.Context, u *domain.User, id int64, mt domain.MealType) (*domain.FoodLog, error) {
	if !mt.Valid() {
		return nil, fmt.Errorf("%w: unknown meal type %q", ErrInvalidInput, mt)
	}
	f, err := s.repo.SetMealType(ctx, id, u.ID, mt)
	return f, wrapNotFound(err)
}

// Confirm accepts a pending estimate so it counts towards the day.
func (s *FoodService) Confirm(ctx context.Context, u *domain.User, id int64) (*domain.FoodLog, error) {
	f, err := s.repo.Confirm(ctx, id, u.ID)
	return f, wrapNotFound(err)
}

// Discard drops an entry, pending or confirmed.
func (s *FoodService) Discard(ctx context.Context, u *domain.User, id int64) error {
	return wrapNotFound(s.repo.SoftDelete(ctx, id, u.ID))
}

// Day returns the totals and entries of one local day, with the user's calorie
// budget attached so the caller can render the remainder.
func (s *FoodService) Day(ctx context.Context, u *domain.User, day time.Time) (domain.DayTotals, []*domain.FoodLog, error) {
	totals, err := s.repo.DayTotals(ctx, u.ID, day)
	if err != nil {
		return totals, nil, err
	}
	totals.Limit = u.DailyCalorieLimit

	entries, err := s.repo.ListDay(ctx, u.ID, day)
	if err != nil {
		return totals, nil, err
	}
	return totals, entries, nil
}

// Today is Day for the user's current local day.
func (s *FoodService) Today(ctx context.Context, u *domain.User) (domain.DayTotals, []*domain.FoodLog, error) {
	return s.Day(ctx, u, u.LocalDate(s.now()))
}

// DailySeries returns per-day totals for the last `days` local days, ordered by
// day.
func (s *FoodService) DailySeries(ctx context.Context, u *domain.User, days int) ([]domain.DayTotals, error) {
	from := u.LocalDate(s.now()).AddDate(0, 0, -(days - 1))
	series, err := s.repo.DailyTotalsSince(ctx, u.ID, from)
	if err != nil {
		return nil, err
	}
	for i := range series {
		series[i].Limit = u.DailyCalorieLimit
	}
	return series, nil
}

// LatestConfirmed returns the newest confirmed entry, for undo.
func (s *FoodService) LatestConfirmed(ctx context.Context, u *domain.User) (*domain.FoodLog, error) {
	f, err := s.repo.LatestConfirmed(ctx, u.ID)
	return f, wrapNotFound(err)
}

// PurgeStalePending discards estimates the user never answered, so an abandoned
// confirmation does not sit around forever.
func (s *FoodService) PurgeStalePending(ctx context.Context, olderThan time.Duration) (int64, error) {
	return s.repo.PurgeStalePending(ctx, olderThan)
}

// IsUnavailable reports whether an error means the model could not be reached,
// which callers answer by offering manual entry.
func IsUnavailable(err error) bool { return errors.Is(err, ErrEstimationUnavailable) }
