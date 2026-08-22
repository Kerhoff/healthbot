package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/service"
)

func TestParseTimes(t *testing.T) {
	tests := []struct {
		in      string
		want    []string
		wantErr bool
	}{
		{in: "08:00,20:00", want: []string{"08:00", "20:00"}},
		{in: " 20:00 , 08:00 ", want: []string{"08:00", "20:00"}}, // sorted
		{in: "08:00,08:00", want: []string{"08:00"}},              // deduplicated
		{in: "8:00", wantErr: true},
		{in: "24:00", wantErr: true},
		{in: "08:60", wantErr: true},
		{in: "", wantErr: true},
		{in: "morning", wantErr: true},
	}

	for _, tc := range tests {
		got, err := service.ParseTimes(tc.in)
		if tc.wantErr {
			if !errors.Is(err, service.ErrInvalidInput) {
				t.Errorf("ParseTimes(%q) error = %v, want ErrInvalidInput", tc.in, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseTimes(%q): %v", tc.in, err)
			continue
		}
		if len(got) != len(tc.want) {
			t.Errorf("ParseTimes(%q) = %v, want %v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("ParseTimes(%q) = %v, want %v", tc.in, got, tc.want)
				break
			}
		}
	}
}

// TestDueDosesIsIdempotent covers the reminder duplication defect: the job runs
// every minute, and only the first run for a slot may produce a reminder. The
// guarantee comes from the unique index on (medication_id, scheduled_at), which
// the fake repository mirrors.
func TestDueDosesIsIdempotent(t *testing.T) {
	repo := &fakeMedRepo{}
	u := testUser()
	now := time.Date(2026, 6, 15, 8, 2, 0, 0, testTZ)
	svc := service.NewMedicationService(repo, clockAt(now))

	if _, err := svc.Add(context.Background(), u, service.AddMedicationInput{
		Name: "Metformin", Dosage: 500, Unit: "mg", Frequency: "daily", Times: "08:00,20:00",
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	first, err := svc.DueDoses(context.Background(), u, 15*time.Minute)
	if err != nil {
		t.Fatalf("DueDoses: %v", err)
	}
	if len(first) != 1 {
		t.Fatalf("first run produced %d doses, want 1 (only the 08:00 slot is due)", len(first))
	}

	second, err := svc.DueDoses(context.Background(), u, 15*time.Minute)
	if err != nil {
		t.Fatalf("DueDoses: %v", err)
	}
	if len(second) != 0 {
		t.Errorf("second run produced %d doses, want 0", len(second))
	}
}

// TestDueDosesIgnoresLongPastSlots stops a restart from replaying a whole day
// of reminders at once.
func TestDueDosesIgnoresLongPastSlots(t *testing.T) {
	repo := &fakeMedRepo{}
	u := testUser()
	now := time.Date(2026, 6, 15, 19, 0, 0, 0, testTZ) // eleven hours after 08:00
	svc := service.NewMedicationService(repo, clockAt(now))

	if _, err := svc.Add(context.Background(), u, service.AddMedicationInput{
		Name: "Metformin", Dosage: 500, Unit: "mg", Frequency: "daily", Times: "08:00",
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	doses, err := svc.DueDoses(context.Background(), u, 15*time.Minute)
	if err != nil {
		t.Fatalf("DueDoses: %v", err)
	}
	if len(doses) != 0 {
		t.Errorf("produced %d doses for a slot eleven hours old, want 0", len(doses))
	}
}

// TestSnoozePreservesTheSchedule is the fix for the snooze defect: overwriting
// scheduled_at destroyed the original slot and let the job create a duplicate.
func TestSnoozePreservesTheSchedule(t *testing.T) {
	repo := &fakeMedRepo{}
	u := testUser()
	now := time.Date(2026, 6, 15, 8, 0, 0, 0, testTZ)
	svc := service.NewMedicationService(repo, clockAt(now))

	if _, err := svc.Add(context.Background(), u, service.AddMedicationInput{
		Name: "Metformin", Dosage: 500, Unit: "mg", Frequency: "daily", Times: "08:00",
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	doses, err := svc.DueDoses(context.Background(), u, 15*time.Minute)
	if err != nil || len(doses) != 1 {
		t.Fatalf("DueDoses = %v, %v", doses, err)
	}
	original := doses[0].ScheduledAt

	until, err := svc.Snooze(context.Background(), u, doses[0].ID)
	if err != nil {
		t.Fatalf("Snooze: %v", err)
	}
	if want := now.Add(service.SnoozeFor); !until.Equal(want) {
		t.Errorf("snoozed until %v, want %v", until, want)
	}

	dose, err := repo.DoseByID(context.Background(), doses[0].ID, u.ID)
	if err != nil {
		t.Fatalf("DoseByID: %v", err)
	}
	if !dose.ScheduledAt.Equal(original) {
		t.Errorf("ScheduledAt = %v, want the original %v — snoozing must not rewrite the schedule",
			dose.ScheduledAt, original)
	}

	// The slot is still occupied, so the job cannot create a second dose.
	again, err := svc.DueDoses(context.Background(), u, 15*time.Minute)
	if err != nil {
		t.Fatalf("DueDoses: %v", err)
	}
	for _, d := range again {
		if d.ID != dose.ID {
			t.Errorf("a duplicate dose %d was created for an already-snoozed slot", d.ID)
		}
	}
}

func TestAdherenceCountsUnansweredDosesAsMissed(t *testing.T) {
	repo := &fakeMedRepo{}
	u := testUser()
	svc := service.NewMedicationService(repo, clockAt(testNow))

	taken := testNow.Add(-24 * time.Hour)
	repo.doses = append(repo.doses,
		&domain.MedicationLog{ID: 1, UserID: u.ID, ScheduledAt: taken, LocalDate: day(taken), TakenAt: &taken},
		&domain.MedicationLog{ID: 2, UserID: u.ID, ScheduledAt: taken, LocalDate: day(taken), Skipped: true},
		// Long past and never answered.
		&domain.MedicationLog{ID: 3, UserID: u.ID, ScheduledAt: taken, LocalDate: day(taken)},
		// Due an hour ago: still legitimately pending, not missed.
		&domain.MedicationLog{
			ID: 4, UserID: u.ID,
			ScheduledAt: testNow.Add(-time.Hour), LocalDate: day(testNow),
		},
	)

	a, err := svc.Adherence(context.Background(), u, 30)
	if err != nil {
		t.Fatalf("Adherence: %v", err)
	}
	if a.Taken != 1 || a.Skipped != 1 || a.Missed != 1 {
		t.Errorf("adherence = %d taken / %d skipped / %d missed, want 1/1/1", a.Taken, a.Skipped, a.Missed)
	}
	if got := a.Rate(); got < 33 || got > 34 {
		t.Errorf("Rate = %.1f, want about 33.3", got)
	}
}

func TestAddRejectsBadInput(t *testing.T) {
	svc := service.NewMedicationService(&fakeMedRepo{}, clockAt(testNow))

	tests := []service.AddMedicationInput{
		{Name: "", Dosage: 500, Unit: "mg", Times: "08:00"},
		{Name: "x", Dosage: 0, Unit: "mg", Times: "08:00"},
		{Name: "x", Dosage: 500, Unit: "mg", Times: "nonsense"},
	}
	for _, in := range tests {
		if _, err := svc.Add(context.Background(), testUser(), in); !errors.Is(err, service.ErrInvalidInput) {
			t.Errorf("Add(%+v) error = %v, want ErrInvalidInput", in, err)
		}
	}
}
