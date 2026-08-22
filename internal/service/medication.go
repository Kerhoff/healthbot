package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/storage"
)

// SnoozeFor is how long a deferred dose is pushed back.
const SnoozeFor = 30 * time.Minute

// MedicationRepo is the persistence MedicationService needs.
type MedicationRepo interface {
	Insert(ctx context.Context, m *domain.Medication) (*domain.Medication, error)
	ListActive(ctx context.Context, userID int64) ([]*domain.Medication, error)
	Deactivate(ctx context.Context, medID, userID int64) error
	InsertDose(ctx context.Context, userID, medID int64, scheduledAt, localDate time.Time) (*domain.MedicationLog, error)
	DoseByID(ctx context.Context, id, userID int64) (*domain.MedicationLog, error)
	Pending(ctx context.Context, userID int64, now time.Time) ([]*domain.MedicationLog, error)
	DueForReminder(ctx context.Context, userID int64, now time.Time) ([]*domain.MedicationLog, error)
	ListDay(ctx context.Context, userID int64, day time.Time) ([]*domain.MedicationLog, error)
	ListSince(ctx context.Context, userID int64, from time.Time) ([]*domain.MedicationLog, error)
	MarkTaken(ctx context.Context, id, userID int64, at time.Time) error
	Snooze(ctx context.Context, id, userID int64, until time.Time) error
	MarkSkipped(ctx context.Context, id, userID int64) error
}

// MedicationService manages prescriptions and their dose log.
type MedicationService struct {
	repo MedicationRepo
	now  Clock
}

// NewMedicationService builds a medication service.
func NewMedicationService(repo MedicationRepo, now Clock) *MedicationService {
	if now == nil {
		now = SystemClock
	}
	return &MedicationService{repo: repo, now: now}
}

// AddMedicationInput describes a new prescription.
type AddMedicationInput struct {
	Name      string
	Dosage    float64
	Unit      string
	Frequency string
	Times     string
}

var timeOfDay = regexp.MustCompile(`^([01]\d|2[0-3]):([0-5]\d)$`)

// ParseTimes validates a comma-separated list of HH:MM times and returns them
// sorted and deduplicated.
func ParseTimes(raw string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		t := strings.TrimSpace(part)
		if t == "" {
			continue
		}
		if !timeOfDay.MatchString(t) {
			return nil, fmt.Errorf("%w: %q is not a HH:MM time", ErrInvalidInput, t)
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: give at least one time, e.g. 08:00,20:00", ErrInvalidInput)
	}
	sort.Strings(out)
	return out, nil
}

// Add creates a prescription.
func (s *MedicationService) Add(ctx context.Context, u *domain.User, in AddMedicationInput) (*domain.Medication, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	if in.Dosage <= 0 || in.Dosage > 100000 {
		return nil, fmt.Errorf("%w: dosage out of range", ErrInvalidInput)
	}
	times, err := ParseTimes(in.Times)
	if err != nil {
		return nil, err
	}
	return s.repo.Insert(ctx, &domain.Medication{
		UserID:    u.ID,
		Name:      name,
		Dosage:    in.Dosage,
		Unit:      in.Unit,
		Frequency: in.Frequency,
		Times:     times,
	})
}

// List returns the active prescriptions.
func (s *MedicationService) List(ctx context.Context, u *domain.User) ([]*domain.Medication, error) {
	return s.repo.ListActive(ctx, u.ID)
}

// Deactivate stops a prescription.
func (s *MedicationService) Deactivate(ctx context.Context, u *domain.User, medID int64) error {
	return wrapNotFound(s.repo.Deactivate(ctx, medID, u.ID))
}

// Pending lists doses still awaiting an answer.
func (s *MedicationService) Pending(ctx context.Context, u *domain.User) ([]*domain.MedicationLog, error) {
	return s.repo.Pending(ctx, u.ID, s.now())
}

// DaySchedule returns the schedule of the user's current local day.
func (s *MedicationService) DaySchedule(ctx context.Context, u *domain.User) ([]*domain.MedicationLog, error) {
	return s.repo.ListDay(ctx, u.ID, u.LocalDate(s.now()))
}

// Take marks a dose as taken.
func (s *MedicationService) Take(ctx context.Context, u *domain.User, doseID int64) error {
	return wrapNotFound(s.repo.MarkTaken(ctx, doseID, u.ID, s.now()))
}

// Snooze defers a dose. The original schedule is preserved, so the reminder job
// still recognises the slot and cannot create a duplicate for it.
func (s *MedicationService) Snooze(ctx context.Context, u *domain.User, doseID int64) (time.Time, error) {
	until := s.now().Add(SnoozeFor)
	if err := s.repo.Snooze(ctx, doseID, u.ID, until); err != nil {
		return time.Time{}, wrapNotFound(err)
	}
	return until, nil
}

// Skip records a deliberately missed dose.
func (s *MedicationService) Skip(ctx context.Context, u *domain.User, doseID int64) error {
	return wrapNotFound(s.repo.MarkSkipped(ctx, doseID, u.ID))
}

// Adherence summarises taken versus skipped doses over a period.
type Adherence struct {
	Taken   int
	Skipped int
	Missed  int
}

// Total is every dose that came due in the period.
func (a Adherence) Total() int { return a.Taken + a.Skipped + a.Missed }

// Rate is the fraction of doses actually taken, in percent.
func (a Adherence) Rate() float64 {
	if a.Total() == 0 {
		return 0
	}
	return float64(a.Taken) / float64(a.Total()) * 100
}

// Adherence computes adherence for the last `days` local days. A dose that was
// never answered and whose time has long passed counts as missed rather than
// pending, otherwise adherence would silently improve by ignoring it.
func (s *MedicationService) Adherence(ctx context.Context, u *domain.User, days int) (Adherence, error) {
	from := u.LocalDate(s.now()).AddDate(0, 0, -(days - 1))
	logs, err := s.repo.ListSince(ctx, u.ID, from)
	if err != nil {
		return Adherence{}, err
	}

	var a Adherence
	cutoff := s.now().Add(-12 * time.Hour)
	for _, l := range logs {
		switch {
		case l.TakenAt != nil:
			a.Taken++
		case l.Skipped:
			a.Skipped++
		case l.ScheduledAt.Before(cutoff):
			a.Missed++
		}
	}
	return a, nil
}

// DueDoses materialises the doses that have come due for a user and returns the
// ones that were newly created, so the caller can send exactly one reminder per
// slot. Idempotency comes from the unique index on (medication_id,
// scheduled_at): a second run inserts nothing and reports nothing.
func (s *MedicationService) DueDoses(ctx context.Context, u *domain.User, window time.Duration) ([]*domain.MedicationLog, error) {
	meds, err := s.repo.ListActive(ctx, u.ID)
	if err != nil {
		return nil, err
	}

	now := s.now()
	local := now.In(u.Loc())
	var created []*domain.MedicationLog

	for _, m := range meds {
		for _, t := range m.Times {
			scheduled, err := scheduledAt(local, t, u.Loc())
			if err != nil {
				continue
			}
			// Only slots whose moment has passed, and not so long ago that a
			// restart would replay a whole day of reminders at once.
			age := now.Sub(scheduled)
			if age < 0 || age > window {
				continue
			}
			dose, err := s.repo.InsertDose(ctx, u.ID, m.ID, scheduled, u.LocalDate(scheduled))
			if errors.Is(err, storage.ErrDuplicateDoseSlot) {
				continue // already reminded for this slot
			}
			if err != nil {
				return created, err
			}
			created = append(created, dose)
		}
	}

	// Snoozed doses whose deferral has elapsed need a fresh nudge; they are
	// existing rows, so they never appear in the insert path above.
	resnooze, err := s.repo.DueForReminder(ctx, u.ID, now)
	if err != nil {
		return created, err
	}
	created = append(created, resnooze...)

	return created, nil
}

func scheduledAt(local time.Time, hhmm string, loc *time.Location) (time.Time, error) {
	if !timeOfDay.MatchString(hhmm) {
		return time.Time{}, fmt.Errorf("%w: bad time %q", ErrInvalidInput, hhmm)
	}
	var h, m int
	if _, err := fmt.Sscanf(hhmm, "%d:%d", &h, &m); err != nil {
		return time.Time{}, fmt.Errorf("%w: bad time %q", ErrInvalidInput, hhmm)
	}
	return time.Date(local.Year(), local.Month(), local.Day(), h, m, 0, 0, loc), nil
}
