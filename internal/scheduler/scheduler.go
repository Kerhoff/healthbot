// Package scheduler runs the bot's periodic jobs.
package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/kerhoff/healthbot/internal/domain"
)

// Users enumerates the people the jobs act on.
type Users interface {
	All(ctx context.Context) ([]*domain.User, error)
}

// Fasting is the fasting behaviour the jobs need.
type Fasting interface {
	AbandonStale(ctx context.Context, maxAge time.Duration) ([]*domain.FastSession, error)
}

// Medication is the medication behaviour the jobs need.
type Medication interface {
	DueDoses(ctx context.Context, u *domain.User, window time.Duration) ([]*domain.MedicationLog, error)
}

// Food is the food behaviour the jobs need.
type Food interface {
	PurgeStalePending(ctx context.Context, olderThan time.Duration) (int64, error)
}

// Exporter pushes a metrics sample for every user.
type Exporter interface {
	Export(ctx context.Context) error
}

// Notifier delivers messages to a user. Implemented by the Telegram layer, so
// the scheduler itself stays free of chat concerns.
type Notifier interface {
	NotifyFastAbandoned(u *domain.User, f *domain.FastSession) error
	NotifyDoseDue(u *domain.User, dose *domain.MedicationLog) error
}

// Config tunes the jobs.
type Config struct {
	// AbandonFastAfter is how long a session may stay open before it is closed
	// as abandoned.
	AbandonFastAfter time.Duration
	AbandonFastCron  string
	ReminderCron     string
	// ExportCron is how often the metrics snapshot is pushed.
	ExportCron string
	// ReminderWindow is how far back a due dose is still worth announcing. It
	// stops a restart from replaying a whole day of reminders at once.
	ReminderWindow time.Duration
	// PendingFoodTTL is how long an unconfirmed estimate survives.
	PendingFoodTTL time.Duration
}

// Scheduler owns the cron jobs.
type Scheduler struct {
	cron   *cron.Cron
	cfg    Config
	users  Users
	fast   Fasting
	meds   Medication
	food   Food
	notes  Notifier
	export Exporter
	log    *slog.Logger
}

// New builds a scheduler. Jobs run in UTC; anything that needs a user's local
// time derives it from that user's timezone.
func New(cfg Config, users Users, fast Fasting, meds Medication, food Food,
	notes Notifier, export Exporter, log *slog.Logger,
) *Scheduler {
	return &Scheduler{
		cron:   cron.New(cron.WithLocation(time.UTC)),
		cfg:    cfg,
		users:  users,
		fast:   fast,
		meds:   meds,
		food:   food,
		notes:  notes,
		export: export,
		log:    log,
	}
}

// Start registers and launches the jobs.
func (s *Scheduler) Start(ctx context.Context) error {
	if _, err := s.cron.AddFunc(s.cfg.AbandonFastCron, func() { s.closeStaleFasts(ctx) }); err != nil {
		return err
	}
	if _, err := s.cron.AddFunc(s.cfg.ReminderCron, func() { s.sendDoseReminders(ctx) }); err != nil {
		return err
	}
	if _, err := s.cron.AddFunc("@every 1h", func() { s.purgePendingFood(ctx) }); err != nil {
		return err
	}
	if s.export != nil && s.cfg.ExportCron != "" {
		if _, err := s.cron.AddFunc(s.cfg.ExportCron, func() { s.exportMetrics(ctx) }); err != nil {
			return err
		}
	}
	s.cron.Start()
	s.log.Info("scheduler started",
		"abandon_fast_cron", s.cfg.AbandonFastCron,
		"reminder_cron", s.cfg.ReminderCron,
		"abandon_after", s.cfg.AbandonFastAfter)
	return nil
}

// Stop halts the scheduler and waits for running jobs to finish.
func (s *Scheduler) Stop() {
	<-s.cron.Stop().Done()
}

// closeStaleFasts marks sessions left open too long as abandoned. They are not
// counted as completed fasts: the user forgot to press stop, so treating the
// session as a real 60-hour fast would corrupt every average.
func (s *Scheduler) closeStaleFasts(ctx context.Context) {
	sessions, err := s.fast.AbandonStale(ctx, s.cfg.AbandonFastAfter)
	if err != nil {
		s.log.Error("could not close stale fasting sessions", "error", err)
		return
	}
	if len(sessions) == 0 {
		return
	}
	s.log.Info("closed stale fasting sessions", "count", len(sessions))

	byUser, err := s.usersByID(ctx)
	if err != nil {
		return
	}
	for _, f := range sessions {
		u, ok := byUser[f.UserID]
		if !ok {
			continue
		}
		if err := s.notes.NotifyFastAbandoned(u, f); err != nil {
			s.log.Warn("could not notify about an abandoned fast",
				"user_id", f.UserID, "error", err)
		}
	}
}

// sendDoseReminders materialises due doses and announces the new ones.
func (s *Scheduler) sendDoseReminders(ctx context.Context) {
	users, err := s.users.All(ctx)
	if err != nil {
		s.log.Error("could not list users", "error", err)
		return
	}

	for _, u := range users {
		doses, err := s.meds.DueDoses(ctx, u, s.cfg.ReminderWindow)
		if err != nil {
			s.log.Error("could not compute due doses", "user_id", u.ID, "error", err)
			continue
		}
		for _, d := range doses {
			if err := s.notes.NotifyDoseDue(u, d); err != nil {
				s.log.Warn("could not send a dose reminder",
					"user_id", u.ID, "dose_id", d.ID, "error", err)
			}
		}
	}
}

// purgePendingFood discards estimates the user never answered.
func (s *Scheduler) purgePendingFood(ctx context.Context) {
	n, err := s.food.PurgeStalePending(ctx, s.cfg.PendingFoodTTL)
	if err != nil {
		s.log.Error("could not purge stale pending food entries", "error", err)
		return
	}
	if n > 0 {
		s.log.Info("purged stale pending food entries", "count", n)
	}
}

// exportMetrics pushes the current state of every user.
func (s *Scheduler) exportMetrics(ctx context.Context) {
	if err := s.export.Export(ctx); err != nil {
		s.log.Warn("could not export metrics", "error", err)
	}
}

func (s *Scheduler) usersByID(ctx context.Context) (map[int64]*domain.User, error) {
	users, err := s.users.All(ctx)
	if err != nil {
		s.log.Error("could not list users", "error", err)
		return nil, err
	}
	byID := make(map[int64]*domain.User, len(users))
	for _, u := range users {
		byID[u.ID] = u
	}
	return byID, nil
}
