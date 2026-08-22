DROP INDEX IF EXISTS idx_fasting_logs_user_local_date;
CREATE INDEX IF NOT EXISTS idx_fasting_logs_user_started
    ON fasting_logs (user_id, started_at DESC);

ALTER TABLE fasting_logs DROP CONSTRAINT IF EXISTS fasting_logs_no_overlap;
DROP INDEX IF EXISTS uq_fasting_logs_one_active;

ALTER TABLE fasting_logs DROP CONSTRAINT IF EXISTS fasting_logs_target_hours_sane;
ALTER TABLE fasting_logs DROP CONSTRAINT IF EXISTS fasting_logs_end_after_start;
ALTER TABLE fasting_logs DROP CONSTRAINT IF EXISTS fasting_logs_open_iff_active;
ALTER TABLE fasting_logs DROP CONSTRAINT IF EXISTS fasting_logs_status_valid;

ALTER TABLE fasting_logs
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS local_date,
    DROP COLUMN IF EXISTS target_hours,
    DROP COLUMN IF EXISTS status;
