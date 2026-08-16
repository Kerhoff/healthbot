package domain_test

import (
	"testing"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

func amsterdam(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		t.Skipf("timezone database unavailable: %v", err)
	}
	return loc
}

// TestLocalDateUsesUserTimezone is the regression test for the day-boundary
// defect: totals were grouped by DATE(recorded_at) evaluated in the database
// session timezone (UTC in the container), so a late-evening entry landed on
// the previous day for anyone east of UTC.
func TestLocalDateUsesUserTimezone(t *testing.T) {
	loc := amsterdam(t)
	u := &domain.User{Timezone: "Europe/Amsterdam", Location: loc}

	tests := []struct {
		name     string
		instant  time.Time
		wantDate string
	}{
		{
			name: "late evening local is still the same local day",
			// 23:30 CEST on 14 June is 21:30 UTC on 14 June.
			instant:  time.Date(2026, 6, 14, 21, 30, 0, 0, time.UTC),
			wantDate: "2026-06-14",
		},
		{
			name: "just past local midnight is the next local day",
			// 00:30 CEST on 15 June is 22:30 UTC on 14 June. Grouping by the
			// UTC date would put this on the 14th.
			instant:  time.Date(2026, 6, 14, 22, 30, 0, 0, time.UTC),
			wantDate: "2026-06-15",
		},
		{
			name: "winter offset is one hour, not two",
			// 00:30 CET on 15 January is 23:30 UTC on 14 January.
			instant:  time.Date(2026, 1, 14, 23, 30, 0, 0, time.UTC),
			wantDate: "2026-01-15",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := u.LocalDate(tc.instant).Format("2006-01-02")
			if got != tc.wantDate {
				t.Errorf("LocalDate(%s) = %s, want %s", tc.instant, got, tc.wantDate)
			}
		})
	}
}

func TestLocalDateFallsBackToUTC(t *testing.T) {
	u := &domain.User{Timezone: "Nowhere/Nothing"} // Location left nil
	instant := time.Date(2026, 6, 14, 22, 30, 0, 0, time.UTC)

	if got := u.LocalDate(instant).Format("2006-01-02"); got != "2026-06-14" {
		t.Errorf("LocalDate = %s, want the UTC day 2026-06-14", got)
	}
}

func TestFoodLogRescale(t *testing.T) {
	protein, carbs, fat := 20.0, 50.0, 10.0
	calories := 400
	f := &domain.FoodLog{
		PortionG: 200,
		Calories: &calories,
		ProteinG: &protein,
		CarbsG:   &carbs,
		FatG:     &fat,
	}

	gotCal, gotP, gotC, gotF := f.Rescale(300)
	if gotCal != 600 {
		t.Errorf("calories = %d, want 600", gotCal)
	}
	if gotP != 30 || gotC != 75 || gotF != 15 {
		t.Errorf("macros = %.0f/%.0f/%.0f, want 30/75/15", gotP, gotC, gotF)
	}
}

func TestFoodLogRescaleRejectsNonPositivePortion(t *testing.T) {
	calories := 400
	f := &domain.FoodLog{PortionG: 0, Calories: &calories}

	if cal, p, c, fat := f.Rescale(100); cal != 400 || p != 0 || c != 0 || fat != 0 {
		t.Errorf("Rescale on a zero portion = %d/%.0f/%.0f/%.0f, want the original calories and no macros",
			cal, p, c, fat)
	}
}

func TestFastProgress(t *testing.T) {
	target := 16.0
	start := time.Date(2026, 6, 14, 20, 0, 0, 0, time.UTC)
	f := &domain.FastSession{StartedAt: start, TargetHours: &target}

	now := start.Add(8 * time.Hour)
	if got := f.Progress(now); got != 0.5 {
		t.Errorf("Progress = %v, want 0.5", got)
	}

	noTarget := &domain.FastSession{StartedAt: start}
	if got := noTarget.Progress(now); got != 0 {
		t.Errorf("Progress without a target = %v, want 0", got)
	}
}

func TestMealTypeForHour(t *testing.T) {
	tests := map[int]domain.MealType{
		7: domain.Breakfast, 10: domain.Breakfast,
		11: domain.Lunch, 15: domain.Lunch,
		16: domain.Dinner, 21: domain.Dinner,
		22: domain.Snack, 2: domain.Snack,
	}
	for hour, want := range tests {
		if got := domain.MealTypeForHour(hour); got != want {
			t.Errorf("MealTypeForHour(%d) = %s, want %s", hour, got, want)
		}
	}
}

func TestFormatDose(t *testing.T) {
	if got := domain.FormatDose(500, "mg"); got != "500mg" {
		t.Errorf("FormatDose(500) = %s, want 500mg", got)
	}
	if got := domain.FormatDose(2.5, "ml"); got != "2.5ml" {
		t.Errorf("FormatDose(2.5) = %s, want 2.5ml", got)
	}
}

func TestDayTotalsRemaining(t *testing.T) {
	limit := 2000
	withLimit := domain.DayTotals{Calories: 1500, Limit: &limit}
	if got, ok := withLimit.Remaining(); !ok || got != 500 {
		t.Errorf("Remaining = %d/%v, want 500/true", got, ok)
	}

	over := domain.DayTotals{Calories: 2400, Limit: &limit}
	if got, _ := over.Remaining(); got != -400 {
		t.Errorf("Remaining when over = %d, want -400", got)
	}

	if _, ok := (domain.DayTotals{Calories: 1500}).Remaining(); ok {
		t.Error("Remaining without a limit should report false")
	}
}
