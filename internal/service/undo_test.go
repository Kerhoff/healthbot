package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/service"
)

func TestUndoRemovesTheNewestEntryAcrossTrackers(t *testing.T) {
	u := testUser()

	weightRepo := &fakeWeightRepo{}
	foodRepo := &fakeFoodRepo{}
	fastRepo := &fakeFastingRepo{}

	weighedAt := testNow.Add(-3 * time.Hour)
	weightRepo.rows = append(weightRepo.rows, &domain.WeightLog{
		ID: 1, UserID: u.ID, RecordedAt: weighedAt, LocalDate: day(weighedAt), WeightKg: 80,
	})

	// The food entry is the most recent of the three.
	ateAt := testNow.Add(-1 * time.Hour)
	foodRepo.rows = append(foodRepo.rows, &domain.FoodLog{
		ID: 1, UserID: u.ID, RecordedAt: ateAt, LocalDate: day(ateAt),
		PortionG: 200, Calories: ptr(450), Title: ptr("pasta"),
		Source: domain.SourceManual, Confirmed: true,
	})

	fastEnd := testNow.Add(-2 * time.Hour)
	fastRepo.sessions = append(fastRepo.sessions, &domain.FastSession{
		ID: 1, UserID: u.ID, StartedAt: fastEnd.Add(-16 * time.Hour), EndedAt: &fastEnd,
		Status: domain.FastCompleted, LocalDate: day(fastEnd),
	})

	undo := service.NewUndoService(
		service.NewWeightService(weightRepo, clockAt(testNow)),
		newFoodService(foodRepo, nil, testNow),
		service.NewFastingService(fastRepo, clockAt(testNow)),
	)

	res, err := undo.UndoLast(context.Background(), u)
	if err != nil {
		t.Fatalf("UndoLast: %v", err)
	}
	if res.Kind != service.UndoFood {
		t.Errorf("Kind = %s, want food (the newest entry)", res.Kind)
	}
	if len(foodRepo.rows) != 0 {
		t.Error("the food entry should have been removed")
	}
	if len(weightRepo.rows) != 1 || len(fastRepo.sessions) != 1 {
		t.Error("only the newest entry may be removed")
	}

	// The next undo takes the fasting session, now the newest survivor.
	res, err = undo.UndoLast(context.Background(), u)
	if err != nil {
		t.Fatalf("second UndoLast: %v", err)
	}
	if res.Kind != service.UndoFast {
		t.Errorf("Kind = %s, want fast", res.Kind)
	}
}

func TestUndoWithNothingRecorded(t *testing.T) {
	undo := service.NewUndoService(
		service.NewWeightService(&fakeWeightRepo{}, clockAt(testNow)),
		newFoodService(&fakeFoodRepo{}, nil, testNow),
		service.NewFastingService(&fakeFastingRepo{}, clockAt(testNow)),
	)

	if _, err := undo.UndoLast(context.Background(), testUser()); !errors.Is(err, service.ErrNothingToUndo) {
		t.Errorf("error = %v, want ErrNothingToUndo", err)
	}
}

// TestUndoIgnoresPendingFood: an unconfirmed estimate is not an entry yet, so
// undo must not consume it instead of the user's last real action.
func TestUndoIgnoresPendingFood(t *testing.T) {
	u := testUser()
	weightRepo := &fakeWeightRepo{}
	foodRepo := &fakeFoodRepo{}

	weighedAt := testNow.Add(-3 * time.Hour)
	weightRepo.rows = append(weightRepo.rows, &domain.WeightLog{
		ID: 1, UserID: u.ID, RecordedAt: weighedAt, LocalDate: day(weighedAt), WeightKg: 80,
	})
	pendingAt := testNow.Add(-time.Minute)
	foodRepo.rows = append(foodRepo.rows, &domain.FoodLog{
		ID: 1, UserID: u.ID, RecordedAt: pendingAt, LocalDate: day(pendingAt),
		PortionG: 100, Calories: ptr(100), Source: domain.SourceLLMText, Confirmed: false,
	})

	undo := service.NewUndoService(
		service.NewWeightService(weightRepo, clockAt(testNow)),
		newFoodService(foodRepo, nil, testNow),
		service.NewFastingService(&fakeFastingRepo{}, clockAt(testNow)),
	)

	res, err := undo.UndoLast(context.Background(), u)
	if err != nil {
		t.Fatalf("UndoLast: %v", err)
	}
	if res.Kind != service.UndoWeight {
		t.Errorf("Kind = %s, want weight — a pending estimate is not an entry", res.Kind)
	}
}
