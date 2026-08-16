package service

import (
	"context"
	"errors"

	"github.com/kerhoff/healthbot/internal/domain"
)

// SnapshotService samples a user's current state for metrics export.
type SnapshotService struct {
	weight       *WeightService
	fasting      *FastingService
	food         *FoodService
	medication   *MedicationService
	measurements *MeasurementService
	users        UserLister
}

// UserLister enumerates users.
type UserLister interface {
	All(ctx context.Context) ([]*domain.User, error)
}

// NewSnapshotService builds a snapshot service.
func NewSnapshotService(
	users UserLister,
	weight *WeightService,
	fasting *FastingService,
	food *FoodService,
	medication *MedicationService,
	measurements *MeasurementService,
) *SnapshotService {
	return &SnapshotService{
		users:        users,
		weight:       weight,
		fasting:      fasting,
		food:         food,
		medication:   medication,
		measurements: measurements,
	}
}

// Users lists everyone to export metrics for.
func (s *SnapshotService) Users(ctx context.Context) ([]*domain.User, error) {
	return s.users.All(ctx)
}

// Snapshot samples one user's current state. Missing data is left at its zero
// value rather than failing the whole export.
func (s *SnapshotService) Snapshot(ctx context.Context, u *domain.User) (domain.Snapshot, error) {
	snap := domain.Snapshot{Measurements: map[string]float64{}, CalorieLimit: u.DailyCalorieLimit}

	if w, err := s.weight.Latest(ctx, u); err == nil {
		kg := w.WeightKg
		snap.WeightKg = &kg
	} else if !errors.Is(err, ErrNotFound) {
		return snap, err
	}

	if trend, err := s.weight.Trend(ctx, u, 7); err == nil && len(trend.Points) > 0 {
		ma := trend.Points[len(trend.Points)-1].MA7
		snap.WeightMA7Kg = &ma
	}

	totals, _, err := s.food.Today(ctx, u)
	if err != nil {
		return snap, err
	}
	snap.CaloriesToday = totals.Calories
	snap.ProteinToday = totals.Protein
	snap.CarbsToday = totals.Carbs
	snap.FatToday = totals.Fat

	if f, err := s.fasting.Status(ctx, u); err == nil {
		snap.FastActive = true
		snap.FastHours = f.Elapsed(s.fasting.now()).Hours()
	} else if !errors.Is(err, ErrNotFasting) {
		return snap, err
	}

	if adherence, err := s.medication.Adherence(ctx, u, 30); err == nil {
		snap.AdherenceRate = adherence.Rate()
	}

	if m, err := s.measurements.Latest(ctx, u); err == nil {
		for _, p := range m.Parts() {
			snap.Measurements[p.Name] = p.Value
		}
	} else if !errors.Is(err, ErrNotFound) {
		return snap, err
	}

	return snap, nil
}
