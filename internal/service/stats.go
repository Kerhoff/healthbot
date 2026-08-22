package service

import (
	"context"
	"errors"

	"github.com/kerhoff/healthbot/internal/domain"
)

// Report is everything the statistics view needs for one period.
type Report struct {
	Days      int
	Weight    WeightTrend
	Fasting   FastingSummary
	Nutrition NutritionSummary
	Adherence Adherence
	Deltas    Deltas
	DaySeries []domain.DayTotals
}

// NutritionSummary averages nutrition over the days that actually have entries,
// not over the whole period: dividing by the period length would report a
// misleadingly low daily intake for someone who logged only three days.
type NutritionSummary struct {
	DaysLogged  int
	Entries     int
	AvgCalories float64
	AvgProtein  float64
	AvgCarbs    float64
	AvgFat      float64
	DaysOver    int
}

// StatsService assembles a report from the other services.
type StatsService struct {
	weight       *WeightService
	fasting      *FastingService
	food         *FoodService
	medication   *MedicationService
	measurements *MeasurementService
}

// NewStatsService builds a statistics service.
func NewStatsService(
	weight *WeightService,
	fasting *FastingService,
	food *FoodService,
	medication *MedicationService,
	measurements *MeasurementService,
) *StatsService {
	return &StatsService{
		weight:       weight,
		fasting:      fasting,
		food:         food,
		medication:   medication,
		measurements: measurements,
	}
}

// Build assembles the report for the last `days` local days.
func (s *StatsService) Build(ctx context.Context, u *domain.User, days int) (*Report, error) {
	if days <= 0 {
		return nil, errors.New("days must be positive")
	}
	rep := &Report{Days: days}

	trend, err := s.weight.Trend(ctx, u, days)
	if err != nil {
		return nil, err
	}
	rep.Weight = trend

	fasting, err := s.fasting.Summary(ctx, u, days)
	if err != nil {
		return nil, err
	}
	rep.Fasting = fasting

	series, err := s.food.DailySeries(ctx, u, days)
	if err != nil {
		return nil, err
	}
	rep.DaySeries = series
	rep.Nutrition = summarise(series, u.DailyCalorieLimit)

	adherence, err := s.medication.Adherence(ctx, u, days)
	if err != nil {
		return nil, err
	}
	rep.Adherence = adherence

	deltas, err := s.measurements.Deltas(ctx, u, days)
	if err != nil {
		return nil, err
	}
	rep.Deltas = deltas

	return rep, nil
}

func summarise(series []domain.DayTotals, limit *int) NutritionSummary {
	var n NutritionSummary
	if len(series) == 0 {
		return n
	}
	for _, d := range series {
		n.DaysLogged++
		n.Entries += d.Entries
		n.AvgCalories += float64(d.Calories)
		n.AvgProtein += d.Protein
		n.AvgCarbs += d.Carbs
		n.AvgFat += d.Fat
		if limit != nil && d.Calories > *limit {
			n.DaysOver++
		}
	}
	days := float64(n.DaysLogged)
	n.AvgCalories /= days
	n.AvgProtein /= days
	n.AvgCarbs /= days
	n.AvgFat /= days
	return n
}
