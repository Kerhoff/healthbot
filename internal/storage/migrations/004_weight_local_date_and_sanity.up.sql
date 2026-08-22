-- Weight logs gain a local calendar day, a sanity range and soft delete.

ALTER TABLE weight_logs
    ADD COLUMN IF NOT EXISTS local_date DATE,
    ADD COLUMN IF NOT EXISTS note       TEXT,
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

UPDATE weight_logs w
   SET local_date = (w.recorded_at AT TIME ZONE u.timezone)::date
  FROM users u
 WHERE u.id = w.user_id
   AND w.local_date IS NULL;

ALTER TABLE weight_logs ALTER COLUMN local_date SET NOT NULL;

-- Guards against a fat-fingered "7.5" or "755" being trended as real data.
ALTER TABLE weight_logs DROP CONSTRAINT IF EXISTS weight_logs_kg_sane;
ALTER TABLE weight_logs
    ADD CONSTRAINT weight_logs_kg_sane
    CHECK (weight_kg >= 20 AND weight_kg <= 400);

DROP INDEX IF EXISTS idx_weight_logs_user_recorded;
CREATE INDEX IF NOT EXISTS idx_weight_logs_user_local_date
    ON weight_logs (user_id, local_date DESC, recorded_at DESC)
    WHERE deleted_at IS NULL;
