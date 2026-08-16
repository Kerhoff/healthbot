// Package config loads runtime configuration from the environment. Secrets are
// never read from files committed to the repository.
package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config is the fully resolved runtime configuration.
type Config struct {
	BotToken    string
	DBDSN       string
	DefaultTZ   string
	HealthzPort int
	LogLevel    string

	// AllowedTelegramIDs gates every update before any other work happens.
	// An empty list is a startup error, never "allow everyone".
	AllowedTelegramIDs []int64

	LLM       LLMConfig
	RateLimit RateLimitConfig
	Metrics   MetricsConfig
	Scheduler SchedulerConfig
}

// LLMConfig configures the nutrition estimator.
type LLMConfig struct {
	APIKey      string
	BaseURL     string
	TextModel   string
	VisionModel string
	Timeout     time.Duration
	MaxRetries  int
	MaxImageMB  int
}

// Enabled reports whether food estimation can run at all.
func (l LLMConfig) Enabled() bool { return l.APIKey != "" }

// RateLimitConfig bounds how often one user may spend LLM budget. It is applied
// separately from the allowlist: being allowed in is not a licence to burn the
// API key.
type RateLimitConfig struct {
	LLMPerHour int
	LLMBurst   int
}

// MetricsConfig configures the VictoriaMetrics export.
type MetricsConfig struct {
	ImportURL string
	UserLabel string
	Timeout   time.Duration
}

// Enabled reports whether metrics should be pushed.
func (m MetricsConfig) Enabled() bool { return m.ImportURL != "" }

// SchedulerConfig configures the cron jobs.
type SchedulerConfig struct {
	// AbandonFastAfter is how long an unclosed fasting session may run before
	// it is closed as abandoned and dropped from statistics.
	AbandonFastAfter time.Duration
	// AbandonFastCron is when to look for such sessions.
	AbandonFastCron string
	// ReminderCron is how often medication reminders are evaluated.
	ReminderCron string
}

// Load reads configuration from the environment and validates it. It fails
// loudly rather than falling back to permissive defaults for anything that
// controls access or spend.
func Load() (*Config, error) {
	v := viper.New()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	v.SetDefault("TZ", "Europe/Amsterdam")
	v.SetDefault("HEALTHZ_PORT", 8080)
	v.SetDefault("LOG_LEVEL", "info")

	v.SetDefault("OPENAI_BASE_URL", "")
	v.SetDefault("OPENAI_TEXT_MODEL", "gpt-4o-mini")
	v.SetDefault("OPENAI_VISION_MODEL", "gpt-4o")
	v.SetDefault("OPENAI_TIMEOUT", "30s")
	v.SetDefault("OPENAI_MAX_RETRIES", 3)
	v.SetDefault("OPENAI_MAX_IMAGE_MB", 8)

	v.SetDefault("RATE_LIMIT_LLM_PER_HOUR", 30)
	v.SetDefault("RATE_LIMIT_LLM_BURST", 5)

	v.SetDefault("VM_IMPORT_URL", "")
	v.SetDefault("VM_USER_LABEL", "")
	v.SetDefault("VM_TIMEOUT", "5s")

	v.SetDefault("FAST_ABANDON_AFTER", "48h")
	v.SetDefault("FAST_ABANDON_CRON", "@every 15m")
	v.SetDefault("REMINDER_CRON", "@every 1m")

	cfg := &Config{
		BotToken:    v.GetString("BOT_TOKEN"),
		DBDSN:       v.GetString("DB_DSN"),
		DefaultTZ:   v.GetString("TZ"),
		HealthzPort: v.GetInt("HEALTHZ_PORT"),
		LogLevel:    v.GetString("LOG_LEVEL"),

		LLM: LLMConfig{
			APIKey:      v.GetString("OPENAI_API_KEY"),
			BaseURL:     v.GetString("OPENAI_BASE_URL"),
			TextModel:   v.GetString("OPENAI_TEXT_MODEL"),
			VisionModel: v.GetString("OPENAI_VISION_MODEL"),
			Timeout:     v.GetDuration("OPENAI_TIMEOUT"),
			MaxRetries:  v.GetInt("OPENAI_MAX_RETRIES"),
			MaxImageMB:  v.GetInt("OPENAI_MAX_IMAGE_MB"),
		},
		RateLimit: RateLimitConfig{
			LLMPerHour: v.GetInt("RATE_LIMIT_LLM_PER_HOUR"),
			LLMBurst:   v.GetInt("RATE_LIMIT_LLM_BURST"),
		},
		Metrics: MetricsConfig{
			ImportURL: v.GetString("VM_IMPORT_URL"),
			UserLabel: v.GetString("VM_USER_LABEL"),
			Timeout:   v.GetDuration("VM_TIMEOUT"),
		},
		Scheduler: SchedulerConfig{
			AbandonFastAfter: v.GetDuration("FAST_ABANDON_AFTER"),
			AbandonFastCron:  v.GetString("FAST_ABANDON_CRON"),
			ReminderCron:     v.GetString("REMINDER_CRON"),
		},
	}

	ids, err := parseIDs(v.GetString("ALLOWED_TELEGRAM_IDS"), v.GetString("ALLOWED_TELEGRAM_ID"))
	if err != nil {
		return nil, err
	}
	cfg.AllowedTelegramIDs = ids

	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) validate() error {
	if c.BotToken == "" {
		return fmt.Errorf("BOT_TOKEN is required")
	}
	if c.DBDSN == "" {
		return fmt.Errorf("DB_DSN is required")
	}
	// An empty allowlist used to mean "allow everyone", which left the OpenAI
	// key reachable by any stranger who found the bot. Refuse to start instead.
	if len(c.AllowedTelegramIDs) == 0 {
		return fmt.Errorf("ALLOWED_TELEGRAM_IDS is required and must list at least one Telegram user id")
	}
	if _, err := time.LoadLocation(c.DefaultTZ); err != nil {
		return fmt.Errorf("TZ %q is not a valid IANA timezone: %w", c.DefaultTZ, err)
	}
	if c.HealthzPort <= 0 || c.HealthzPort > 65535 {
		return fmt.Errorf("HEALTHZ_PORT %d is out of range", c.HealthzPort)
	}
	if c.LLM.Enabled() {
		if c.LLM.TextModel == "" || c.LLM.VisionModel == "" {
			return fmt.Errorf("OPENAI_TEXT_MODEL and OPENAI_VISION_MODEL must be set when OPENAI_API_KEY is present")
		}
		if c.LLM.Timeout <= 0 {
			return fmt.Errorf("OPENAI_TIMEOUT must be positive")
		}
		if c.LLM.MaxRetries < 0 {
			return fmt.Errorf("OPENAI_MAX_RETRIES must not be negative")
		}
	}
	if c.RateLimit.LLMPerHour <= 0 {
		return fmt.Errorf("RATE_LIMIT_LLM_PER_HOUR must be positive")
	}
	if c.RateLimit.LLMBurst <= 0 {
		return fmt.Errorf("RATE_LIMIT_LLM_BURST must be positive")
	}
	if c.Scheduler.AbandonFastAfter <= 0 {
		return fmt.Errorf("FAST_ABANDON_AFTER must be positive")
	}
	return nil
}

// parseIDs accepts a comma-separated list and falls back to the legacy
// single-id variable so existing deployments keep working across the upgrade.
func parseIDs(list, legacy string) ([]int64, error) {
	raw := list
	if strings.TrimSpace(raw) == "" {
		raw = legacy
	}
	var ids []int64
	seen := map[int64]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("ALLOWED_TELEGRAM_IDS: %q is not a Telegram user id: %w", part, err)
		}
		if id == 0 {
			return nil, fmt.Errorf("ALLOWED_TELEGRAM_IDS: 0 is not a valid Telegram user id")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}
