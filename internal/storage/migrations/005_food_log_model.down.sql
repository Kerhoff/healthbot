DROP INDEX IF EXISTS idx_meal_logs_user_pending;
DROP INDEX IF EXISTS idx_meal_logs_user_local_date;
CREATE INDEX IF NOT EXISTS idx_meal_logs_user_recorded_confirmed
    ON meal_logs (user_id, recorded_at DESC) WHERE confirmed = TRUE;

ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_meal_type_valid;
ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_macros_nonneg;
ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_portion_positive;
ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_confidence_requires_llm;
ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_confidence_valid;
ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_source_valid;

ALTER TABLE meal_logs
    DROP COLUMN IF EXISTS created_at,
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS local_date,
    DROP COLUMN IF EXISTS title,
    DROP COLUMN IF EXISTS portion_g,
    DROP COLUMN IF EXISTS llm_confidence,
    DROP COLUMN IF EXISTS source;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
         WHERE table_name = 'meal_logs' AND column_name = 'llm_raw'
    ) THEN
        ALTER TABLE meal_logs RENAME COLUMN llm_raw TO ai_raw_response;
    END IF;
END $$;
