DROP TABLE IF EXISTS bot_state;

ALTER TABLE users DROP CONSTRAINT IF EXISTS users_default_fast_hours_sane;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_daily_calorie_limit_sane;

ALTER TABLE users
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS default_fast_hours,
    DROP COLUMN IF EXISTS daily_calorie_limit;
