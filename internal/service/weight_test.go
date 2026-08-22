package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/service"
)

func TestWeightLogRejectsImplausibleValues(t *testing.T) {
	repo := &fakeWeightRepo{}
	svc := service.NewWeightService(repo, clockAt(testNow))

	for _, kg := range []float64{0, 7.5, 19.9, 400.1, 1000} {
		if _, err := svc.Log(context.Background(), testUser(), kg, nil); !errors.Is(err, service.ErrInvalidInput) {
			t.Errorf("Log(%v) error = %v, want ErrInvalidInput", kg, err)
		}
	}
	if len(repo.rows) != 0 {
		t.Errorf("rejected values reached the repository: %d rows", len(repo.rows))
	}
}

func TestWeightLogStoresTheUsersLocalDate(t *testing.T) {
	repo := &fakeWeightRepo{}
	// 23:30 local, which is the previous day in UTC.
	at := time.Date(2026, 6, 15, 23, 30, 0, 0, testTZ)
	svc := service.NewWeightService(repo, clockAt(at))

	got, err := svc.Log(context.Background(), testUser(), 80, nil)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	if want := "2026-06-15"; got.LocalDate.Format("2006-01-02") != want {
		t.Errorf("LocalDate = %s, want %s", got.LocalDate.Format("2006-01-02"), want)
	}
}

// TestWeightTrendMovingAverageUsesACalendarWindow pins the behaviour that
// distinguishes a real seven-day average from "the last seven readings": a gap
// in weigh-ins must shrink the window, not silently reach further back.
func TestWeightTrendMovingAverageUsesACalendarWindow(t *testing.T) {
	repo := &fakeWeightRepo{}
	u := testUser()

	// Weigh-ins on 1 June, 2 June, then a jump to 12 June.
	for _, entry := range []struct {
		date time.Time
		kg   float64
	}{
		{time.Date(2026, 6, 1, 8, 0, 0, 0, testTZ), 80},
		{time.Date(2026, 6, 2, 8, 0, 0, 0, testTZ), 82},
		{time.Date(2026, 6, 12, 8, 0, 0, 0, testTZ), 90},
	} {
		repo.rows = append(repo.rows, &domain.WeightLog{
			UserID: u.ID, RecordedAt: entry.date, LocalDate: day(entry.date), WeightKg: entry.kg,
		})
	}

	svc := service.NewWeightService(repo, clockAt(time.Date(2026, 6, 15, 12, 0, 0, 0, testTZ)))
	trend, err := svc.Trend(context.Background(), u, 30)
	if err != nil {
		t.Fatalf("Trend: %v", err)
	}

	if len(trend.Points) != 3 {
		t.Fatalf("got %d daily points, want 3", len(trend.Points))
	}

	// 2 June: window covers 27 May–2 June, so both readings count.
	if got := trend.Points[1].MA7; got != 81 {
		t.Errorf("MA7 on 2 June = %v, want 81", got)
	}
	if got := trend.Points[1].SamplesInWindow; got != 2 {
		t.Errorf("SamplesInWindow on 2 June = %d, want 2", got)
	}

	// 12 June: window covers 6–12 June, so the early June readings are out of
	// range and the average is that day alone. Averaging "the last seven
	// points" would have produced 84.
	if got := trend.Points[2].MA7; got != 90 {
		t.Errorf("MA7 on 12 June = %v, want 90 (the older readings are outside the window)", got)
	}
	if got := trend.Points[2].SamplesInWindow; got != 1 {
		t.Errorf("SamplesInWindow on 12 June = %d, want 1", got)
	}
}

func TestWeightTrendAveragesMultipleWeighInsPerDay(t *testing.T) {
	repo := &fakeWeightRepo{}
	u := testUser()
	d := time.Date(2026, 6, 10, 0, 0, 0, 0, testTZ)

	for i, kg := range []float64{80, 82} {
		at := d.Add(time.Duration(i) * time.Hour)
		repo.rows = append(repo.rows, &domain.WeightLog{
			UserID: u.ID, RecordedAt: at, LocalDate: day(at), WeightKg: kg,
		})
	}

	svc := service.NewWeightService(repo, clockAt(testNow))
	trend, err := svc.Trend(context.Background(), u, 30)
	if err != nil {
		t.Fatalf("Trend: %v", err)
	}

	if len(trend.Points) != 1 {
		t.Fatalf("got %d daily points, want 1", len(trend.Points))
	}
	if got := trend.Points[0].Value; got != 81 {
		t.Errorf("daily value = %v, want the mean 81", got)
	}
}

func TestWeightTrendDelta(t *testing.T) {
	repo := &fakeWeightRepo{}
	u := testUser()
	for i, kg := range []float64{85, 83, 82} {
		at := time.Date(2026, 6, 10+i, 8, 0, 0, 0, testTZ)
		repo.rows = append(repo.rows, &domain.WeightLog{
			UserID: u.ID, RecordedAt: at, LocalDate: day(at), WeightKg: kg,
		})
	}

	svc := service.NewWeightService(repo, clockAt(testNow))
	trend, err := svc.Trend(context.Background(), u, 30)
	if err != nil {
		t.Fatalf("Trend: %v", err)
	}
	if got := trend.Delta(); got != -3 {
		t.Errorf("Delta = %v, want -3", got)
	}
}

func TestWeightTrendEmpty(t *testing.T) {
	svc := service.NewWeightService(&fakeWeightRepo{}, clockAt(testNow))

	trend, err := svc.Trend(context.Background(), testUser(), 7)
	if err != nil {
		t.Fatalf("Trend: %v", err)
	}
	if trend.Count != 0 || trend.Delta() != 0 || len(trend.Points) != 0 {
		t.Errorf("empty trend = %+v, want zero values", trend)
	}
}
