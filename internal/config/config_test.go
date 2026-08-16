package config_test

import (
	"strings"
	"testing"

	"github.com/kerhoff/healthbot/internal/config"
)

func setBaseEnv(t *testing.T) {
	t.Helper()
	t.Setenv("BOT_TOKEN", "123:abc")
	t.Setenv("DB_DSN", "postgres://localhost/healthbot")
	t.Setenv("ALLOWED_TELEGRAM_IDS", "12345")
	// Viper reads the ambient environment, so anything a previous test or the
	// host might have set has to be neutralised explicitly.
	t.Setenv("ALLOWED_TELEGRAM_ID", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("TZ", "Europe/Amsterdam")
}

// TestEmptyAllowlistIsFatal is the security regression test: the previous
// build treated an unset allowlist as "allow everyone", which left the OpenAI
// key reachable by any stranger who found the bot.
func TestEmptyAllowlistIsFatal(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("ALLOWED_TELEGRAM_IDS", "")

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load succeeded with an empty allowlist; it must refuse to start")
	}
	if !strings.Contains(err.Error(), "ALLOWED_TELEGRAM_IDS") {
		t.Errorf("error = %v, want it to name the missing variable", err)
	}
}

func TestAllowlistParsing(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("ALLOWED_TELEGRAM_IDS", " 111 , 222,111 ")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.AllowedTelegramIDs) != 2 {
		t.Fatalf("ids = %v, want two entries with the duplicate removed", cfg.AllowedTelegramIDs)
	}
	if cfg.AllowedTelegramIDs[0] != 111 || cfg.AllowedTelegramIDs[1] != 222 {
		t.Errorf("ids = %v, want [111 222]", cfg.AllowedTelegramIDs)
	}
}

// TestLegacySingleIDStillWorks keeps existing deployments running across the
// upgrade without an immediate config change.
func TestLegacySingleIDStillWorks(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("ALLOWED_TELEGRAM_IDS", "")
	t.Setenv("ALLOWED_TELEGRAM_ID", "999")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.AllowedTelegramIDs) != 1 || cfg.AllowedTelegramIDs[0] != 999 {
		t.Errorf("ids = %v, want [999]", cfg.AllowedTelegramIDs)
	}
}

func TestAllowlistRejectsNonNumericEntries(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("ALLOWED_TELEGRAM_IDS", "111,notanid")

	if _, err := config.Load(); err == nil {
		t.Fatal("Load accepted a non-numeric Telegram id")
	}
}

func TestRequiredVariables(t *testing.T) {
	for _, missing := range []string{"BOT_TOKEN", "DB_DSN"} {
		t.Run(missing, func(t *testing.T) {
			setBaseEnv(t)
			t.Setenv(missing, "")

			if _, err := config.Load(); err == nil {
				t.Fatalf("Load succeeded without %s", missing)
			}
		})
	}
}

func TestInvalidTimezoneIsRejected(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("TZ", "Mars/Olympus_Mons")

	if _, err := config.Load(); err == nil {
		t.Fatal("Load accepted an unknown timezone")
	}
}

func TestLLMDefaults(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-test")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.LLM.Enabled() {
		t.Fatal("LLM should be enabled when a key is present")
	}
	// The models must be configurable and must not be identical by default:
	// a small model for text, a full one for vision.
	if cfg.LLM.TextModel == "" || cfg.LLM.VisionModel == "" {
		t.Errorf("models = %q/%q, want non-empty defaults", cfg.LLM.TextModel, cfg.LLM.VisionModel)
	}
	if cfg.LLM.TextModel == cfg.LLM.VisionModel {
		t.Errorf("text and vision models are both %q; the defaults should differ", cfg.LLM.TextModel)
	}
	if cfg.LLM.MaxRetries < 1 || cfg.LLM.Timeout <= 0 {
		t.Errorf("retries/timeout = %d/%v, want sensible defaults", cfg.LLM.MaxRetries, cfg.LLM.Timeout)
	}
}

func TestLLMModelOverride(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-test")
	t.Setenv("OPENAI_TEXT_MODEL", "my-text-model")
	t.Setenv("OPENAI_VISION_MODEL", "my-vision-model")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LLM.TextModel != "my-text-model" || cfg.LLM.VisionModel != "my-vision-model" {
		t.Errorf("models = %q/%q, want the overrides", cfg.LLM.TextModel, cfg.LLM.VisionModel)
	}
}

func TestMetricsAreOptional(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("VM_IMPORT_URL", "")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Metrics.Enabled() {
		t.Error("metrics should be disabled without an import URL")
	}
}
