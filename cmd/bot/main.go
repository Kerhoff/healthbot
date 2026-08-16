// Command bot runs the HealthBot Telegram bot.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	// The image is distroless, so the host has no zoneinfo database. Local day
	// boundaries are the whole point of this bot, so the tz database is
	// embedded in the binary rather than assumed to be present.
	_ "time/tzdata"

	tele "gopkg.in/telebot.v3"

	"github.com/kerhoff/healthbot/internal/config"
	"github.com/kerhoff/healthbot/internal/handlers"
	"github.com/kerhoff/healthbot/internal/llm"
	"github.com/kerhoff/healthbot/internal/metrics"
	"github.com/kerhoff/healthbot/internal/scheduler"
	"github.com/kerhoff/healthbot/internal/service"
	"github.com/kerhoff/healthbot/internal/storage"
)

const (
	// updateTimeout bounds the work one update may do, including model calls.
	updateTimeout = 90 * time.Second
	// sessionTTL is how long an unfinished wizard survives.
	sessionTTL = 15 * time.Minute
	// pendingFoodTTL is how long an unconfirmed estimate survives.
	pendingFoodTTL = 24 * time.Hour
	// reminderWindow is how far back a due dose is still announced, so a
	// restart cannot replay a whole day of reminders at once.
	reminderWindow = 15 * time.Minute
	// maxPhotoBytes caps what is read from a photo upload.
	maxPhotoBytes = 12 << 20
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}

	log := newLogger(cfg.LogLevel)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := storage.Migrate(cfg.DBDSN); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	log.Info("migrations applied")

	pool, err := storage.Connect(ctx, cfg.DBDSN)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()
	log.Info("database connected")

	// Repositories.
	users := storage.NewUserRepo(pool)
	botState := storage.NewBotStateRepo(pool)
	weightRepo := storage.NewWeightRepo(pool)
	fastingRepo := storage.NewFastingRepo(pool)
	foodRepo := storage.NewFoodRepo(pool)
	medRepo := storage.NewMedicationRepo(pool)
	measureRepo := storage.NewMeasurementRepo(pool)

	// Services.
	clock := service.SystemClock
	limiter := service.NewRateLimiter(cfg.RateLimit.LLMPerHour, cfg.RateLimit.LLMBurst, clock)

	var nutritionist service.Nutritionist
	if client := llm.New(cfg.LLM, log); client != nil {
		nutritionist = client
		log.Info("nutrition estimation enabled",
			"text_model", cfg.LLM.TextModel, "vision_model", cfg.LLM.VisionModel)
	} else {
		log.Warn("no OpenAI key configured; only manual food entry will be available")
	}

	weightSvc := service.NewWeightService(weightRepo, clock)
	fastingSvc := service.NewFastingService(fastingRepo, clock)
	foodSvc := service.NewFoodService(foodRepo, nutritionist, limiter, clock)
	medSvc := service.NewMedicationService(medRepo, clock)
	measureSvc := service.NewMeasurementService(measureRepo, clock)
	statsSvc := service.NewStatsService(weightSvc, fastingSvc, foodSvc, medSvc, measureSvc)
	undoSvc := service.NewUndoService(weightSvc, foodSvc, fastingSvc)
	snapshotSvc := service.NewSnapshotService(users, weightSvc, fastingSvc, foodSvc, medSvc, measureSvc)

	// Telegram.
	dedup, err := handlers.NewDeduplicator(ctx, botState, log)
	if err != nil {
		return fmt.Errorf("load update cursor: %w", err)
	}

	bot, err := tele.NewBot(tele.Settings{
		Token: cfg.BotToken,
		// Resuming from the stored offset is what stops Telegram from
		// re-delivering everything that was in flight when the process died.
		Poller: &tele.LongPoller{
			Timeout:      10 * time.Second,
			LastUpdateID: int(dedup.LastUpdateID()),
		},
		OnError: func(err error, c tele.Context) {
			var updateID int
			if c != nil {
				updateID = c.Update().ID
			}
			log.Error("handler returned an error", "update_id", updateID, "error", err)
		},
	})
	if err != nil {
		return fmt.Errorf("telegram: %w", err)
	}
	log.Info("authorised with Telegram", "username", bot.Me.Username)

	sessions := handlers.NewSessionStore(sessionTTL, time.Now)
	done := make(chan struct{})
	defer close(done)
	go sessions.GC(done, time.Minute)

	h := handlers.New(handlers.Deps{
		Bot:           bot,
		Log:           log,
		Sessions:      sessions,
		Weight:        weightSvc,
		Fasting:       fastingSvc,
		Food:          foodSvc,
		Medication:    medSvc,
		Measurements:  measureSvc,
		Stats:         statsSvc,
		Undo:          undoSvc,
		Settings:      users,
		MaxPhotoBytes: maxPhotoBytes,
	})
	h.Register(ctx, cfg.AllowedTelegramIDs, dedup, cfg.DefaultTZ, users, updateTimeout)

	// Metrics export is optional; a typed nil would still satisfy the
	// scheduler's interface, so the variable stays nil when it is disabled.
	var exporter scheduler.Exporter
	if e := metrics.NewExporter(metrics.New(cfg.Metrics, log), snapshotSvc, log); e != nil {
		exporter = e
		log.Info("metrics export enabled", "url", cfg.Metrics.ImportURL)
	}

	sched := scheduler.New(scheduler.Config{
		AbandonFastAfter: cfg.Scheduler.AbandonFastAfter,
		AbandonFastCron:  cfg.Scheduler.AbandonFastCron,
		ReminderCron:     cfg.Scheduler.ReminderCron,
		ExportCron:       "@every 5m",
		ReminderWindow:   reminderWindow,
		PendingFoodTTL:   pendingFoodTTL,
	}, users, fastingSvc, medSvc, foodSvc, h, exporter, log)

	if err := sched.Start(ctx); err != nil {
		return fmt.Errorf("scheduler: %w", err)
	}
	defer sched.Stop()

	healthSrv := startHealthServer(cfg.HealthzPort, pool, log)
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = healthSrv.Shutdown(shutdownCtx)
	}()

	go func() {
		<-ctx.Done()
		log.Info("shutting down")
		bot.Stop()
	}()

	log.Info("bot started")
	bot.Start() // blocks until Stop
	return nil
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}

// pinger is the part of the pool the health check needs.
type pinger interface {
	Ping(ctx context.Context) error
}

// startHealthServer exposes /healthz. It reports the database as well as the
// process, so a pod that cannot reach Postgres is restarted rather than sitting
// there answering "ok" while every write fails.
func startHealthServer(port int, db pinger, log *slog.Logger) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("database unavailable"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		log.Info("health endpoint listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("health endpoint failed", "error", err)
		}
	}()
	return srv
}
