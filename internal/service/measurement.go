package service

import (
	"context"
	"fmt"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// Measurement bounds accepted before the request reaches the database.
const (
	MinMeasurementCm = 10.0
	MaxMeasurementCm = 300.0
)

// MeasurementRepo is the persistence MeasurementService needs.
type MeasurementRepo interface {
	Insert(ctx context.Context, m *domain.BodyMeasurement) (*domain.BodyMeasurement, error)
	Latest(ctx context.Context, userID int64) (*domain.BodyMeasurement, error)
	SinceLocalDate(ctx context.Context, userID int64, from time.Time) ([]*domain.BodyMeasurement, error)
	SoftDelete(ctx context.Context, id, userID int64) error
}

// MeasurementService records tape measurements.
type MeasurementService struct {
	repo MeasurementRepo
	now  Clock
}

// NewMeasurementService builds a measurement service.
func NewMeasurementService(repo MeasurementRepo, now Clock) *MeasurementService {
	if now == nil {
		now = SystemClock
	}
	return &MeasurementService{repo: repo, now: now}
}

// MeasurementInput carries the optional parts of one measurement set.
type MeasurementInput struct {
	Chest *float64
	Waist *float64
	Hips  *float64
	Bicep *float64
	Thigh *float64
}

// Empty reports whether nothing at all was measured.
func (in MeasurementInput) Empty() bool {
	return in.Chest == nil && in.Waist == nil && in.Hips == nil &&
		in.Bicep == nil && in.Thigh == nil
}

// Save records a measurement set for the user's current local day.
func (s *MeasurementService) Save(ctx context.Context, u *domain.User, in MeasurementInput) (*domain.BodyMeasurement, error) {
	if in.Empty() {
		return nil, fmt.Errorf("%w: nothing was measured", ErrInvalidInput)
	}
	for _, v := range []*float64{in.Chest, in.Waist, in.Hips, in.Bicep, in.Thigh} {
		if v != nil && (*v < MinMeasurementCm || *v > MaxMeasurementCm) {
			return nil, fmt.Errorf("%w: measurements must be between %.0f and %.0f cm",
				ErrInvalidInput, MinMeasurementCm, MaxMeasurementCm)
		}
	}

	now := s.now()
	return s.repo.Insert(ctx, &domain.BodyMeasurement{
		UserID:     u.ID,
		RecordedAt: now,
		LocalDate:  u.LocalDate(now),
		ChestCm:    in.Chest,
		WaistCm:    in.Waist,
		HipsCm:     in.Hips,
		BicepCm:    in.Bicep,
		ThighCm:    in.Thigh,
	})
}

// Latest returns the most recent measurement set.
func (s *MeasurementService) Latest(ctx context.Context, u *domain.User) (*domain.BodyMeasurement, error) {
	m, err := s.repo.Latest(ctx, u.ID)
	return m, wrapNotFound(err)
}

// Deltas is the first-to-last change of each measured part over a period.
type Deltas map[string][2]float64

// Deltas compares the earliest and latest measurement of the last `days` days.
func (s *MeasurementService) Deltas(ctx context.Context, u *domain.User, days int) (Deltas, error) {
	from := u.LocalDate(s.now()).AddDate(0, 0, -(days - 1))
	sets, err := s.repo.SinceLocalDate(ctx, u.ID, from)
	if err != nil {
		return nil, err
	}
	out := Deltas{}
	if len(sets) < 2 {
		return out, nil
	}

	first, last := sets[0], sets[len(sets)-1]
	pairs := []struct {
		name     string
		from, to *float64
	}{
		{"chest", first.ChestCm, last.ChestCm},
		{"waist", first.WaistCm, last.WaistCm},
		{"hips", first.HipsCm, last.HipsCm},
		{"bicep", first.BicepCm, last.BicepCm},
		{"thigh", first.ThighCm, last.ThighCm},
	}
	for _, p := range pairs {
		if p.from != nil && p.to != nil {
			out[p.name] = [2]float64{*p.from, *p.to}
		}
	}
	return out, nil
}
