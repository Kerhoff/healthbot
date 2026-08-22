package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/service"
)

func newFoodService(repo *fakeFoodRepo, n service.Nutritionist, now time.Time) *service.FoodService {
	limiter := service.NewRateLimiter(100, 10, clockAt(now))
	return service.NewFoodService(repo, n, limiter, clockAt(now))
}

func TestEstimateFromTextStoresAPendingRow(t *testing.T) {
	repo := &fakeFoodRepo{}
	nut := &fakeNutritionist{
		available: true,
		estimate: &domain.Estimate{
			Title: "oatmeal", PortionG: 250, Calories: 320,
			ProteinG: 12, CarbsG: 54, FatG: 6,
			Confidence: domain.ConfidenceMedium,
			Raw:        []byte(`{"title":"oatmeal"}`),
		},
	}
	svc := newFoodService(repo, nut, testNow)

	f, err := svc.EstimateFromText(context.Background(), testUser(), "oatmeal with a banana")
	if err != nil {
		t.Fatalf("EstimateFromText: %v", err)
	}

	if f.Confirmed {
		t.Error("an estimate must start pending, not confirmed")
	}
	if f.Source != domain.SourceLLMText {
		t.Errorf("Source = %s, want llm_text", f.Source)
	}
	if f.LLMConfidence == nil || *f.LLMConfidence != domain.ConfidenceMedium {
		t.Errorf("LLMConfidence = %v, want medium", f.LLMConfidence)
	}
	if string(f.LLMRaw) != `{"title":"oatmeal"}` {
		t.Errorf("LLMRaw = %s, want the verbatim model response", f.LLMRaw)
	}
	if f.PortionG != 250 {
		t.Errorf("PortionG = %v, want 250", f.PortionG)
	}
}

// TestSourceAndConfidenceAreIndependent pins the modelling decision: the two
// fields answer different questions, so a vision estimate may be low confidence
// and a text estimate high.
func TestSourceAndConfidenceAreIndependent(t *testing.T) {
	tests := []struct {
		name       string
		photo      bool
		confidence domain.Confidence
		wantSource domain.FoodSource
	}{
		{"vision with low confidence", true, domain.ConfidenceLow, domain.SourceLLMVision},
		{"vision with high confidence", true, domain.ConfidenceHigh, domain.SourceLLMVision},
		{"text with high confidence", false, domain.ConfidenceHigh, domain.SourceLLMText},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeFoodRepo{}
			nut := &fakeNutritionist{
				available: true,
				estimate: &domain.Estimate{
					Title: "meal", PortionG: 200, Calories: 400, Confidence: tc.confidence,
				},
			}
			svc := newFoodService(repo, nut, testNow)

			var f *domain.FoodLog
			var err error
			if tc.photo {
				f, err = svc.EstimateFromPhoto(context.Background(), testUser(), []byte("jpeg"), "", "file123")
			} else {
				f, err = svc.EstimateFromText(context.Background(), testUser(), "a meal")
			}
			if err != nil {
				t.Fatalf("estimate: %v", err)
			}

			if f.Source != tc.wantSource {
				t.Errorf("Source = %s, want %s", f.Source, tc.wantSource)
			}
			if f.LLMConfidence == nil || *f.LLMConfidence != tc.confidence {
				t.Errorf("LLMConfidence = %v, want %s", f.LLMConfidence, tc.confidence)
			}
		})
	}
}

// TestAdjustPortionRescalesMacros is the payoff for storing macros per portion
// rather than as an opaque total.
func TestAdjustPortionRescalesMacros(t *testing.T) {
	repo := &fakeFoodRepo{}
	nut := &fakeNutritionist{
		available: true,
		estimate: &domain.Estimate{
			Title: "rice", PortionG: 100, Calories: 130,
			ProteinG: 3, CarbsG: 28, FatG: 0.3, Confidence: domain.ConfidenceHigh,
		},
	}
	svc := newFoodService(repo, nut, testNow)

	f, err := svc.EstimateFromText(context.Background(), testUser(), "rice")
	if err != nil {
		t.Fatalf("EstimateFromText: %v", err)
	}

	adjusted, err := svc.AdjustPortion(context.Background(), testUser(), f.ID, 250)
	if err != nil {
		t.Fatalf("AdjustPortion: %v", err)
	}

	if adjusted.PortionG != 250 {
		t.Errorf("PortionG = %v, want 250", adjusted.PortionG)
	}
	if got := adjusted.Kcal(); got != 325 {
		t.Errorf("calories = %d, want 325", got)
	}
	protein, carbs, _ := adjusted.Macros()
	if protein != 7.5 || carbs != 70 {
		t.Errorf("macros = %.1f/%.1f, want 7.5/70", protein, carbs)
	}
}

func TestScalePortionClampsToTheAllowedRange(t *testing.T) {
	repo := &fakeFoodRepo{}
	u := testUser()
	repo.rows = append(repo.rows, &domain.FoodLog{
		ID: 1, UserID: u.ID, PortionG: 1, Calories: ptr(10), Source: domain.SourceManual,
	})
	repo.nextID = 1
	svc := newFoodService(repo, &fakeNutritionist{available: true}, testNow)

	f, err := svc.ScalePortion(context.Background(), u, 1, 0.9)
	if err != nil {
		t.Fatalf("ScalePortion: %v", err)
	}
	if f.PortionG != service.MinPortionG {
		t.Errorf("PortionG = %v, want the minimum %v", f.PortionG, service.MinPortionG)
	}
}

// TestManualEntryCarriesNoConfidence matches the CHECK constraint
// meal_logs_confidence_requires_llm: a hand-typed entry has no model opinion.
func TestManualEntryCarriesNoConfidence(t *testing.T) {
	repo := &fakeFoodRepo{}
	svc := newFoodService(repo, nil, testNow)

	f, err := svc.LogManual(context.Background(), testUser(), service.ManualEntry{
		Title: "chicken", PortionG: 180, Calories: 300, ProteinG: 55,
	})
	if err != nil {
		t.Fatalf("LogManual: %v", err)
	}

	if f.Source != domain.SourceManual {
		t.Errorf("Source = %s, want manual", f.Source)
	}
	if f.LLMConfidence != nil {
		t.Errorf("LLMConfidence = %v, want nil for a manual entry", *f.LLMConfidence)
	}
	if !f.Confirmed {
		t.Error("a manual entry needs no review and should be confirmed on save")
	}
}

func TestLogManualRejectsAnImpossiblePortion(t *testing.T) {
	svc := newFoodService(&fakeFoodRepo{}, nil, testNow)

	for _, portion := range []float64{0, -5, 6000} {
		_, err := svc.LogManual(context.Background(), testUser(), service.ManualEntry{
			Title: "x", PortionG: portion, Calories: 100,
		})
		if !errors.Is(err, service.ErrInvalidInput) {
			t.Errorf("LogManual(portion=%v) error = %v, want ErrInvalidInput", portion, err)
		}
	}
}

func TestEstimationUnavailableWithoutAModel(t *testing.T) {
	svc := newFoodService(&fakeFoodRepo{}, nil, testNow)

	if svc.EstimationAvailable() {
		t.Error("EstimationAvailable must be false without a model")
	}
	_, err := svc.EstimateFromText(context.Background(), testUser(), "a meal")
	if !errors.Is(err, service.ErrEstimationUnavailable) {
		t.Errorf("error = %v, want ErrEstimationUnavailable", err)
	}
}

func TestEstimationFailureIsReportedAsUnavailable(t *testing.T) {
	nut := &fakeNutritionist{available: true, err: errors.New("upstream is down")}
	svc := newFoodService(&fakeFoodRepo{}, nut, testNow)

	_, err := svc.EstimateFromText(context.Background(), testUser(), "a meal")
	if !errors.Is(err, service.ErrEstimationUnavailable) {
		t.Errorf("error = %v, want ErrEstimationUnavailable so the caller can offer manual entry", err)
	}
}

// TestRateLimitIsSeparateFromTheAllowlist: an allowed user is still not
// entitled to unlimited spend on the API key.
func TestRateLimitIsSeparateFromTheAllowlist(t *testing.T) {
	repo := &fakeFoodRepo{}
	nut := &fakeNutritionist{
		available: true,
		estimate: &domain.Estimate{
			Title: "meal", PortionG: 100, Calories: 200, Confidence: domain.ConfidenceLow,
		},
	}
	// Two calls per hour, burst of two.
	limiter := service.NewRateLimiter(2, 2, clockAt(testNow))
	svc := service.NewFoodService(repo, nut, limiter, clockAt(testNow))

	for i := 0; i < 2; i++ {
		if _, err := svc.EstimateFromText(context.Background(), testUser(), "meal"); err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
	}

	_, err := svc.EstimateFromText(context.Background(), testUser(), "meal")
	if !errors.Is(err, service.ErrRateLimited) {
		t.Errorf("third call error = %v, want ErrRateLimited", err)
	}
	if nut.textCalls != 2 {
		t.Errorf("model was called %d times, want 2 — the limiter must block before the request", nut.textCalls)
	}
}

func TestTodayCarriesTheCalorieBudget(t *testing.T) {
	repo := &fakeFoodRepo{}
	u := testUser()
	u.DailyCalorieLimit = ptr(2000)

	svc := newFoodService(repo, nil, testNow)
	if _, err := svc.LogManual(context.Background(), u, service.ManualEntry{
		Title: "lunch", PortionG: 300, Calories: 750,
	}); err != nil {
		t.Fatalf("LogManual: %v", err)
	}

	totals, entries, err := svc.Today(context.Background(), u)
	if err != nil {
		t.Fatalf("Today: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	remaining, ok := totals.Remaining()
	if !ok || remaining != 1250 {
		t.Errorf("Remaining = %d/%v, want 1250/true", remaining, ok)
	}
}

// TestPendingEntriesDoNotCountTowardsTheDay is why the confirmation step is
// worth a row: the estimate exists and is editable, but is not yet nutrition.
func TestPendingEntriesDoNotCountTowardsTheDay(t *testing.T) {
	repo := &fakeFoodRepo{}
	nut := &fakeNutritionist{
		available: true,
		estimate: &domain.Estimate{
			Title: "pizza", PortionG: 400, Calories: 1000, Confidence: domain.ConfidenceLow,
		},
	}
	svc := newFoodService(repo, nut, testNow)
	u := testUser()

	f, err := svc.EstimateFromText(context.Background(), u, "pizza")
	if err != nil {
		t.Fatalf("EstimateFromText: %v", err)
	}

	totals, _, err := svc.Today(context.Background(), u)
	if err != nil {
		t.Fatalf("Today: %v", err)
	}
	if totals.Calories != 0 {
		t.Errorf("pending calories counted: %d, want 0", totals.Calories)
	}

	if _, err := svc.Confirm(context.Background(), u, f.ID); err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	totals, _, err = svc.Today(context.Background(), u)
	if err != nil {
		t.Fatalf("Today: %v", err)
	}
	if totals.Calories != 1000 {
		t.Errorf("confirmed calories = %d, want 1000", totals.Calories)
	}
}

func TestDiscardRemovesAPendingEstimate(t *testing.T) {
	repo := &fakeFoodRepo{}
	nut := &fakeNutritionist{
		available: true,
		estimate:  &domain.Estimate{Title: "x", PortionG: 100, Calories: 100},
	}
	svc := newFoodService(repo, nut, testNow)

	f, err := svc.EstimateFromText(context.Background(), testUser(), "x")
	if err != nil {
		t.Fatalf("EstimateFromText: %v", err)
	}
	if err := svc.Discard(context.Background(), testUser(), f.ID); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if _, err := svc.Pending(context.Background(), testUser(), f.ID); !errors.Is(err, service.ErrNotFound) {
		t.Errorf("after discard error = %v, want ErrNotFound", err)
	}
}
