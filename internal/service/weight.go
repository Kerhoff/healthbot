package service

import (
	"context"
	"fmt"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// Weight range accepted before the request reaches the database. The
// authoritative check is the weight_logs_kg_sane constraint; this one exists
// only to give the user a useful message instead of a constraint violation.
const (
	MinWeightKg = 20.0
	MaxWeightKg = 400.0
)

// WeightRepo is the persistence WeightService needs.
type WeightRepo interface {
	Insert(ctx context.Context, w *domain.WeightLog) (*domain.WeightLog, error)
	Latest(ctx context.Context, userID int64) (*domain.WeightLog, error)
	SinceLocalDate(ctx context.Context, userID int64, from time.Time) ([]*domain.WeightLog, error)
	SoftDelete(ctx context.Context, id, userID int64) error
}

// WeightService records weigh-ins and derives trends from them.
type WeightService struct {
	repo WeightRepo
	now  Clock
}

// NewWeightService builds a weight service.
func NewWeightService(repo WeightRepo, now Clock) *WeightService {
	if now == nil {
		now = SystemClock
	}
	return &WeightService{repo: repo, now: now}
}

// Log records a weigh-in for the user's current local day.
func (s *WeightService) Log(ctx context.Context, u *domain.User, kg float64, note *string) (*domain.WeightLog, error) {
	if kg < MinWeightKg || kg > MaxWeightKg {
		return nil, fmt.Errorf("%w: weight must be between %.0f and %.0f kg",
			ErrInvalidInput, MinWeightKg, MaxWeightKg)
	}
	now := s.now()
	return s.repo.Insert(ctx, &domain.WeightLog{
		UserID:     u.ID,
		RecordedAt: now,
		LocalDate:  u.LocalDate(now),
		WeightKg:   kg,
		Note:       note,
	})
}

// Latest returns the most recent weigh-in, or ErrNotFound.
func (s *WeightService) Latest(ctx context.Context, u *domain.User) (*domain.WeightLog, error) {
	w, err := s.repo.Latest(ctx, u.ID)
	return w, wrapNotFound(err)
}

// WeightPoint is one day of the trend series.
type WeightPoint struct {
	Date time.Time
	// Value is the mean of that day's weigh-ins.
	Value float64
	// MA7 is the mean over the trailing seven calendar days, inclusive.
	MA7 float64
	// SamplesInWindow is how many days contributed to MA7. A reader can tell a
	// smoothed value from a single-day one that merely repeats Value.
	SamplesInWindow int
}

// WeightTrend summarises a period of weigh-ins.
type WeightTrend struct {
	Days   int
	Points []WeightPoint
	Count  int
	First  float64
	Last   float64
	Min    float64
	Max    float64
	Avg    float64
}

// Delta is the change from the first to the last weigh-in of the period.
func (t WeightTrend) Delta() float64 {
	if t.Count == 0 {
		return 0
	}
	return t.Last - t.First
}

// Trend builds the daily series and its seven-day moving average for the last
// `days` local days. Days are the user's, not the server's.
func (s *WeightService) Trend(ctx context.Context, u *domain.User, days int) (WeightTrend, error) {
	if days <= 0 {
		return WeightTrend{}, fmt.Errorf("%w: period must be positive", ErrInvalidInput)
	}
	now := s.now()
	from := u.LocalDate(now).AddDate(0, 0, -(days - 1))

	logs, err := s.repo.SinceLocalDate(ctx, u.ID, from)
	if err != nil {
		return WeightTrend{}, err
	}

	trend := WeightTrend{Days: days, Count: len(logs)}
	if len(logs) == 0 {
		return trend, nil
	}

	// Collapse multiple weigh-ins on one day to that day's mean, keeping the
	// days in chronological order.
	type acc struct {
		sum   float64
		count int
	}
	byDay := map[time.Time]*acc{}
	var order []time.Time
	for _, l := range logs {
		a, ok := byDay[l.LocalDate]
		if !ok {
			a = &acc{}
			byDay[l.LocalDate] = a
			order = append(order, l.LocalDate)
		}
		a.sum += l.WeightKg
		a.count++
	}

	trend.First = logs[0].WeightKg
	trend.Last = logs[len(logs)-1].WeightKg
	trend.Min, trend.Max = logs[0].WeightKg, logs[0].WeightKg
	var total float64
	for _, l := range logs {
		total += l.WeightKg
		if l.WeightKg < trend.Min {
			trend.Min = l.WeightKg
		}
		if l.WeightKg > trend.Max {
			trend.Max = l.WeightKg
		}
	}
	trend.Avg = total / float64(len(logs))

	daily := make([]WeightPoint, 0, len(order))
	for _, d := range order {
		a := byDay[d]
		daily = append(daily, WeightPoint{Date: d, Value: a.sum / float64(a.count)})
	}

	// Seven-day moving average over a calendar window, not over the last seven
	// recorded points: skipping three days should widen the gap, not hide it.
	for i := range daily {
		windowStart := daily[i].Date.AddDate(0, 0, -6)
		var sum float64
		var n int
		for j := i; j >= 0; j-- {
			if daily[j].Date.Before(windowStart) {
				break
			}
			sum += daily[j].Value
			n++
		}
		daily[i].MA7 = sum / float64(n)
		daily[i].SamplesInWindow = n
	}

	trend.Points = daily
	return trend, nil
}

// Undo removes a weigh-in.
func (s *WeightService) Undo(ctx context.Context, u *domain.User, id int64) error {
	return wrapNotFound(s.repo.SoftDelete(ctx, id, u.ID))
}
