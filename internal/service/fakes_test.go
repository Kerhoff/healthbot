package service_test

import (
	"context"
	"sort"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/storage"
)

// Fixed reference points so tests never depend on the wall clock.
var (
	testTZ  = time.FixedZone("CEST", 2*60*60)
	testNow = time.Date(2026, 6, 15, 12, 0, 0, 0, testTZ)
)

func testUser() *domain.User {
	return &domain.User{ID: 1, TelegramID: 100, Timezone: "CEST", Location: testTZ}
}

func clockAt(t time.Time) func() time.Time { return func() time.Time { return t } }

func day(t time.Time) time.Time {
	local := t.In(testTZ)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

func ptr[T any](v T) *T { return &v }

// --- weight ---

type fakeWeightRepo struct {
	rows   []*domain.WeightLog
	nextID int64
	err    error
}

func (f *fakeWeightRepo) Insert(_ context.Context, w *domain.WeightLog) (*domain.WeightLog, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.nextID++
	cp := *w
	cp.ID = f.nextID
	f.rows = append(f.rows, &cp)
	return &cp, nil
}

func (f *fakeWeightRepo) Latest(_ context.Context, userID int64) (*domain.WeightLog, error) {
	var best *domain.WeightLog
	for _, w := range f.rows {
		if w.UserID != userID {
			continue
		}
		if best == nil || w.RecordedAt.After(best.RecordedAt) {
			best = w
		}
	}
	if best == nil {
		return nil, storage.ErrNotFound
	}
	return best, nil
}

func (f *fakeWeightRepo) SinceLocalDate(_ context.Context, userID int64, from time.Time) ([]*domain.WeightLog, error) {
	var out []*domain.WeightLog
	for _, w := range f.rows {
		if w.UserID == userID && !w.LocalDate.Before(from) {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RecordedAt.Before(out[j].RecordedAt) })
	return out, nil
}

func (f *fakeWeightRepo) SoftDelete(_ context.Context, id, userID int64) error {
	for i, w := range f.rows {
		if w.ID == id && w.UserID == userID {
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
			return nil
		}
	}
	return storage.ErrNotFound
}

// --- fasting ---

type fakeFastingRepo struct {
	sessions  []*domain.FastSession
	nextID    int64
	startErr  error
	abandoned []*domain.FastSession
}

func (f *fakeFastingRepo) Start(_ context.Context, s *domain.FastSession) (*domain.FastSession, error) {
	if f.startErr != nil {
		return nil, f.startErr
	}
	// Mimic the database: an open session blocks a second one.
	for _, existing := range f.sessions {
		if existing.UserID == s.UserID && existing.Status == domain.FastActive {
			return nil, storage.ErrActiveFastExists
		}
	}
	f.nextID++
	cp := *s
	cp.ID = f.nextID
	cp.Status = domain.FastActive
	f.sessions = append(f.sessions, &cp)
	return &cp, nil
}

func (f *fakeFastingRepo) Active(_ context.Context, userID int64) (*domain.FastSession, error) {
	for _, s := range f.sessions {
		if s.UserID == userID && s.Status == domain.FastActive {
			return s, nil
		}
	}
	return nil, storage.ErrNotFound
}

func (f *fakeFastingRepo) Finish(_ context.Context, userID int64, endedAt time.Time, status domain.FastStatus) (*domain.FastSession, error) {
	for _, s := range f.sessions {
		if s.UserID == userID && s.Status == domain.FastActive {
			s.EndedAt = &endedAt
			s.Status = status
			return s, nil
		}
	}
	return nil, storage.ErrNotFound
}

func (f *fakeFastingRepo) SetTarget(_ context.Context, userID int64, hours float64) error {
	for _, s := range f.sessions {
		if s.UserID == userID && s.Status == domain.FastActive {
			s.TargetHours = &hours
			return nil
		}
	}
	return storage.ErrNotFound
}

// CompletedSince mirrors the repository contract: abandoned sessions are never
// returned, so they cannot reach any statistic.
func (f *fakeFastingRepo) CompletedSince(_ context.Context, userID int64, from time.Time) ([]*domain.FastSession, error) {
	var out []*domain.FastSession
	for _, s := range f.sessions {
		if s.UserID == userID && s.Status == domain.FastCompleted && !s.LocalDate.Before(from) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeFastingRepo) LatestClosed(_ context.Context, userID int64) (*domain.FastSession, error) {
	var best *domain.FastSession
	for _, s := range f.sessions {
		if s.UserID != userID || s.Status == domain.FastActive || s.EndedAt == nil {
			continue
		}
		if best == nil || s.EndedAt.After(*best.EndedAt) {
			best = s
		}
	}
	if best == nil {
		return nil, storage.ErrNotFound
	}
	return best, nil
}

func (f *fakeFastingRepo) AbandonStale(_ context.Context, now time.Time, maxAge time.Duration) ([]*domain.FastSession, error) {
	var out []*domain.FastSession
	for _, s := range f.sessions {
		if s.Status == domain.FastActive && now.Sub(s.StartedAt) > maxAge {
			ended := s.StartedAt.Add(maxAge)
			s.EndedAt = &ended
			s.Status = domain.FastAbandoned
			out = append(out, s)
		}
	}
	f.abandoned = out
	return out, nil
}

func (f *fakeFastingRepo) SoftDelete(_ context.Context, id, userID int64) error {
	for i, s := range f.sessions {
		if s.ID == id && s.UserID == userID {
			f.sessions = append(f.sessions[:i], f.sessions[i+1:]...)
			return nil
		}
	}
	return storage.ErrNotFound
}

// --- food ---

type fakeFoodRepo struct {
	rows   []*domain.FoodLog
	nextID int64
}

func (f *fakeFoodRepo) Insert(_ context.Context, in *domain.FoodLog) (*domain.FoodLog, error) {
	f.nextID++
	cp := *in
	cp.ID = f.nextID
	f.rows = append(f.rows, &cp)
	return &cp, nil
}

func (f *fakeFoodRepo) find(id, userID int64) (*domain.FoodLog, error) {
	for _, r := range f.rows {
		if r.ID == id && r.UserID == userID {
			return r, nil
		}
	}
	return nil, storage.ErrNotFound
}

func (f *fakeFoodRepo) ByID(_ context.Context, id, userID int64) (*domain.FoodLog, error) {
	return f.find(id, userID)
}

func (f *fakeFoodRepo) UpdateEstimate(_ context.Context, id, userID int64, portionG float64,
	calories int, protein, carbs, fat float64,
) (*domain.FoodLog, error) {
	r, err := f.find(id, userID)
	if err != nil {
		return nil, err
	}
	r.PortionG = portionG
	r.Calories = &calories
	r.ProteinG, r.CarbsG, r.FatG = &protein, &carbs, &fat
	return r, nil
}

func (f *fakeFoodRepo) SetMealType(_ context.Context, id, userID int64, mt domain.MealType) (*domain.FoodLog, error) {
	r, err := f.find(id, userID)
	if err != nil {
		return nil, err
	}
	r.MealType = mt
	return r, nil
}

func (f *fakeFoodRepo) Confirm(_ context.Context, id, userID int64) (*domain.FoodLog, error) {
	r, err := f.find(id, userID)
	if err != nil {
		return nil, err
	}
	r.Confirmed = true
	return r, nil
}

func (f *fakeFoodRepo) SoftDelete(_ context.Context, id, userID int64) error {
	for i, r := range f.rows {
		if r.ID == id && r.UserID == userID {
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
			return nil
		}
	}
	return storage.ErrNotFound
}

func (f *fakeFoodRepo) ListDay(_ context.Context, userID int64, d time.Time) ([]*domain.FoodLog, error) {
	var out []*domain.FoodLog
	for _, r := range f.rows {
		if r.UserID == userID && r.Confirmed && r.LocalDate.Equal(d) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeFoodRepo) DayTotals(ctx context.Context, userID int64, d time.Time) (domain.DayTotals, error) {
	rows, _ := f.ListDay(ctx, userID, d)
	totals := domain.DayTotals{Date: d}
	for _, r := range rows {
		p, c, fat := r.Macros()
		totals.Entries++
		totals.Calories += r.Kcal()
		totals.Protein += p
		totals.Carbs += c
		totals.Fat += fat
	}
	return totals, nil
}

func (f *fakeFoodRepo) DailyTotalsSince(_ context.Context, userID int64, from time.Time) ([]domain.DayTotals, error) {
	byDay := map[time.Time]*domain.DayTotals{}
	for _, r := range f.rows {
		if r.UserID != userID || !r.Confirmed || r.LocalDate.Before(from) {
			continue
		}
		t, ok := byDay[r.LocalDate]
		if !ok {
			t = &domain.DayTotals{Date: r.LocalDate}
			byDay[r.LocalDate] = t
		}
		p, c, fat := r.Macros()
		t.Entries++
		t.Calories += r.Kcal()
		t.Protein += p
		t.Carbs += c
		t.Fat += fat
	}
	out := make([]domain.DayTotals, 0, len(byDay))
	for _, t := range byDay {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date.Before(out[j].Date) })
	return out, nil
}

func (f *fakeFoodRepo) LatestConfirmed(_ context.Context, userID int64) (*domain.FoodLog, error) {
	var best *domain.FoodLog
	for _, r := range f.rows {
		if r.UserID != userID || !r.Confirmed {
			continue
		}
		if best == nil || r.RecordedAt.After(best.RecordedAt) {
			best = r
		}
	}
	if best == nil {
		return nil, storage.ErrNotFound
	}
	return best, nil
}

func (f *fakeFoodRepo) PurgeStalePending(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// --- nutritionist ---

type fakeNutritionist struct {
	estimate  *domain.Estimate
	err       error
	textCalls int
	imgCalls  int
	available bool
}

func (f *fakeNutritionist) Available() bool { return f.available }

func (f *fakeNutritionist) EstimateFromText(context.Context, string) (*domain.Estimate, error) {
	f.textCalls++
	return f.estimate, f.err
}

func (f *fakeNutritionist) EstimateFromImage(context.Context, []byte, string) (*domain.Estimate, error) {
	f.imgCalls++
	return f.estimate, f.err
}

// --- medication ---

type fakeMedRepo struct {
	meds   []*domain.Medication
	doses  []*domain.MedicationLog
	nextID int64
}

func (f *fakeMedRepo) Insert(_ context.Context, m *domain.Medication) (*domain.Medication, error) {
	f.nextID++
	cp := *m
	cp.ID = f.nextID
	cp.Active = true
	f.meds = append(f.meds, &cp)
	return &cp, nil
}

func (f *fakeMedRepo) ListActive(_ context.Context, userID int64) ([]*domain.Medication, error) {
	var out []*domain.Medication
	for _, m := range f.meds {
		if m.UserID == userID && m.Active {
			out = append(out, m)
		}
	}
	return out, nil
}

func (f *fakeMedRepo) Deactivate(_ context.Context, medID, userID int64) error {
	for _, m := range f.meds {
		if m.ID == medID && m.UserID == userID {
			m.Active = false
			return nil
		}
	}
	return storage.ErrNotFound
}

// InsertDose mimics the unique index on (medication_id, scheduled_at).
func (f *fakeMedRepo) InsertDose(_ context.Context, userID, medID int64, scheduledAt, localDate time.Time) (*domain.MedicationLog, error) {
	for _, d := range f.doses {
		if d.MedicationID == medID && d.ScheduledAt.Equal(scheduledAt) {
			return nil, storage.ErrDuplicateDoseSlot
		}
	}
	f.nextID++
	dose := &domain.MedicationLog{
		ID: f.nextID, UserID: userID, MedicationID: medID,
		ScheduledAt: scheduledAt, LocalDate: localDate,
	}
	for _, m := range f.meds {
		if m.ID == medID {
			dose.MedName, dose.MedDosage, dose.MedUnit = m.Name, m.Dosage, m.Unit
		}
	}
	f.doses = append(f.doses, dose)
	return dose, nil
}

func (f *fakeMedRepo) DoseByID(_ context.Context, id, userID int64) (*domain.MedicationLog, error) {
	for _, d := range f.doses {
		if d.ID == id && d.UserID == userID {
			return d, nil
		}
	}
	return nil, storage.ErrNotFound
}

func (f *fakeMedRepo) Pending(_ context.Context, userID int64, now time.Time) ([]*domain.MedicationLog, error) {
	var out []*domain.MedicationLog
	for _, d := range f.doses {
		if d.UserID == userID && d.TakenAt == nil && !d.Skipped && !d.ScheduledAt.After(now) {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeMedRepo) DueForReminder(_ context.Context, userID int64, now time.Time) ([]*domain.MedicationLog, error) {
	var out []*domain.MedicationLog
	for _, d := range f.doses {
		if d.UserID == userID && d.SnoozedUntil != nil && !d.SnoozedUntil.After(now) &&
			d.TakenAt == nil && !d.Skipped {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeMedRepo) ListDay(_ context.Context, userID int64, d time.Time) ([]*domain.MedicationLog, error) {
	var out []*domain.MedicationLog
	for _, dose := range f.doses {
		if dose.UserID == userID && dose.LocalDate.Equal(d) {
			out = append(out, dose)
		}
	}
	return out, nil
}

func (f *fakeMedRepo) ListSince(_ context.Context, userID int64, from time.Time) ([]*domain.MedicationLog, error) {
	var out []*domain.MedicationLog
	for _, dose := range f.doses {
		if dose.UserID == userID && !dose.LocalDate.Before(from) {
			out = append(out, dose)
		}
	}
	return out, nil
}

func (f *fakeMedRepo) MarkTaken(ctx context.Context, id, userID int64, at time.Time) error {
	d, err := f.DoseByID(ctx, id, userID)
	if err != nil {
		return err
	}
	d.TakenAt = &at
	d.SnoozedUntil = nil
	return nil
}

func (f *fakeMedRepo) Snooze(ctx context.Context, id, userID int64, until time.Time) error {
	d, err := f.DoseByID(ctx, id, userID)
	if err != nil {
		return err
	}
	d.SnoozedUntil = &until
	return nil
}

func (f *fakeMedRepo) MarkSkipped(ctx context.Context, id, userID int64) error {
	d, err := f.DoseByID(ctx, id, userID)
	if err != nil {
		return err
	}
	d.Skipped = true
	return nil
}
