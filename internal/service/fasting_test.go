package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/service"
	"github.com/kerhoff/healthbot/internal/storage"
)

// TestStartTranslatesTheDatabaseInvariant is the important one: the service
// does not check for a running session before inserting. It attempts the
// insert and maps the constraint violation, which is what closes the race the
// old check-then-insert left open.
func TestStartTranslatesTheDatabaseInvariant(t *testing.T) {
	tests := []struct {
		name    string
		repoErr error
	}{
		{"partial unique index fires", storage.ErrActiveFastExists},
		{"exclusion constraint fires", storage.ErrOverlappingFast},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeFastingRepo{startErr: tc.repoErr}
			svc := service.NewFastingService(repo, clockAt(testNow))

			_, err := svc.Start(context.Background(), testUser(), nil)
			if !errors.Is(err, service.ErrAlreadyFasting) {
				t.Errorf("Start error = %v, want ErrAlreadyFasting", err)
			}
		})
	}
}

func TestStartUsesTheUsersDefaultGoal(t *testing.T) {
	repo := &fakeFastingRepo{}
	svc := service.NewFastingService(repo, clockAt(testNow))

	u := testUser()
	u.DefaultFastHours = ptr(18.0)

	f, err := svc.Start(context.Background(), u, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if f.TargetHours == nil || *f.TargetHours != 18 {
		t.Errorf("TargetHours = %v, want 18", f.TargetHours)
	}
}

func TestStartRejectsAnImplausibleGoal(t *testing.T) {
	svc := service.NewFastingService(&fakeFastingRepo{}, clockAt(testNow))

	for _, hours := range []float64{0, 0.5, 73, 1000} {
		if _, err := svc.Start(context.Background(), testUser(), &hours); !errors.Is(err, service.ErrInvalidInput) {
			t.Errorf("Start(%v) error = %v, want ErrInvalidInput", hours, err)
		}
	}
}

func TestStopWithoutAnOpenSession(t *testing.T) {
	svc := service.NewFastingService(&fakeFastingRepo{}, clockAt(testNow))

	if _, err := svc.Stop(context.Background(), testUser()); !errors.Is(err, service.ErrNotFasting) {
		t.Errorf("Stop error = %v, want ErrNotFasting", err)
	}
}

func TestStartStopRoundTrip(t *testing.T) {
	repo := &fakeFastingRepo{}
	start := time.Date(2026, 6, 14, 20, 0, 0, 0, testTZ)
	svc := service.NewFastingService(repo, clockAt(start))

	if _, err := svc.Start(context.Background(), testUser(), ptr(16.0)); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// A second start must be refused while one is open.
	if _, err := svc.Start(context.Background(), testUser(), nil); !errors.Is(err, service.ErrAlreadyFasting) {
		t.Errorf("second Start error = %v, want ErrAlreadyFasting", err)
	}

	stopped := service.NewFastingService(repo, clockAt(start.Add(16*time.Hour)))
	f, err := stopped.Stop(context.Background(), testUser())
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if f.Status != domain.FastCompleted {
		t.Errorf("status = %s, want completed", f.Status)
	}
	if got := f.Elapsed(testNow).Hours(); got != 16 {
		t.Errorf("elapsed = %v hours, want 16", got)
	}
}

// TestSummaryExcludesAbandonedSessions guards the reason abandoned exists as a
// separate status: a fast the user forgot to close would otherwise be counted
// as a genuine multi-day fast and wreck every average.
func TestSummaryExcludesAbandonedSessions(t *testing.T) {
	repo := &fakeFastingRepo{}
	u := testUser()

	completed := time.Date(2026, 6, 10, 20, 0, 0, 0, testTZ)
	repo.sessions = append(repo.sessions, &domain.FastSession{
		ID: 1, UserID: u.ID, StartedAt: completed, EndedAt: ptr(completed.Add(16 * time.Hour)),
		Status: domain.FastCompleted, LocalDate: day(completed), TargetHours: ptr(16.0),
	})

	// An abandoned 60-hour session that must not be counted.
	abandoned := time.Date(2026, 6, 11, 20, 0, 0, 0, testTZ)
	repo.sessions = append(repo.sessions, &domain.FastSession{
		ID: 2, UserID: u.ID, StartedAt: abandoned, EndedAt: ptr(abandoned.Add(60 * time.Hour)),
		Status: domain.FastAbandoned, LocalDate: day(abandoned),
	})

	svc := service.NewFastingService(repo, clockAt(testNow))
	sum, err := svc.Summary(context.Background(), u, 30)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}

	if sum.Count != 1 {
		t.Errorf("Count = %d, want 1 (the abandoned session must be excluded)", sum.Count)
	}
	if sum.TotalHours != 16 {
		t.Errorf("TotalHours = %v, want 16", sum.TotalHours)
	}
	if sum.GoalsMet != 1 || sum.GoalsSet != 1 {
		t.Errorf("goals = %d/%d, want 1/1", sum.GoalsMet, sum.GoalsSet)
	}
}

func TestAbandonStaleClosesOnlyOldSessions(t *testing.T) {
	repo := &fakeFastingRepo{}
	u := testUser()

	fresh := testNow.Add(-2 * time.Hour)
	stale := testNow.Add(-72 * time.Hour)
	repo.sessions = append(repo.sessions,
		&domain.FastSession{ID: 1, UserID: u.ID, StartedAt: fresh, Status: domain.FastActive},
		&domain.FastSession{ID: 2, UserID: 2, StartedAt: stale, Status: domain.FastActive},
	)

	svc := service.NewFastingService(repo, clockAt(testNow))
	closed, err := svc.AbandonStale(context.Background(), 48*time.Hour)
	if err != nil {
		t.Fatalf("AbandonStale: %v", err)
	}

	if len(closed) != 1 || closed[0].ID != 2 {
		t.Fatalf("closed = %+v, want only session 2", closed)
	}
	if closed[0].Status != domain.FastAbandoned {
		t.Errorf("status = %s, want abandoned", closed[0].Status)
	}
	if repo.sessions[0].Status != domain.FastActive {
		t.Error("the fresh session must stay open")
	}
}
