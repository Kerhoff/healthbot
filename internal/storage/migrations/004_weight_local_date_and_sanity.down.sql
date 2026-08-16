DROP INDEX IF EXISTS idx_weight_logs_user_local_date;
CREATE INDEX IF NOT EXISTS idx_weight_logs_user_recorded
    ON weight_logs (user_id, recorded_at DESC);

ALTER TABLE weight_logs DROP CONSTRAINT IF EXISTS weight_logs_kg_sane;

ALTER TABLE weight_logs
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS note,
    DROP COLUMN IF EXISTS local_date;
