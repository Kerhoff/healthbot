-- User-level settings that drive daily aggregates and fasting goals, plus the
-- polling offset used to drop updates Telegram re-delivers after a restart.

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS daily_calorie_limit INTEGER,
    ADD COLUMN IF NOT EXISTS default_fast_hours  NUMERIC(4,1),
    ADD COLUMN IF NOT EXISTS updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW();

ALTER TABLE users
    DROP CONSTRAINT IF EXISTS users_daily_calorie_limit_sane;
ALTER TABLE users
    ADD CONSTRAINT users_daily_calorie_limit_sane
    CHECK (daily_calorie_limit IS NULL OR daily_calorie_limit BETWEEN 500 AND 10000);

ALTER TABLE users
    DROP CONSTRAINT IF EXISTS users_default_fast_hours_sane;
ALTER TABLE users
    ADD CONSTRAINT users_default_fast_hours_sane
    CHECK (default_fast_hours IS NULL OR default_fast_hours BETWEEN 1 AND 72);

-- Single-row table: the bot runs as one replica and owns one polling cursor.
CREATE TABLE IF NOT EXISTS bot_state (
    id             SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    last_update_id BIGINT      NOT NULL DEFAULT 0,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO bot_state (id) VALUES (1) ON CONFLICT (id) DO NOTHING;
