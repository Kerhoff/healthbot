DROP INDEX IF EXISTS idx_body_measurements_user_local_date;
CREATE INDEX IF NOT EXISTS idx_body_measurements_user_recorded
    ON body_measurements (user_id, recorded_at DESC);

ALTER TABLE body_measurements
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS local_date;

DROP INDEX IF EXISTS idx_medication_logs_user_local_date;
CREATE INDEX IF NOT EXISTS idx_medication_logs_user_scheduled
    ON medication_logs (user_id, scheduled_at DESC);

DROP INDEX IF EXISTS uq_medication_logs_slot;

ALTER TABLE medication_logs DROP CONSTRAINT IF EXISTS medication_logs_not_taken_and_skipped;
ALTER TABLE medication_logs DROP CONSTRAINT IF EXISTS medication_logs_snooze_after_schedule;

ALTER TABLE medication_logs
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS snoozed_until,
    DROP COLUMN IF EXISTS local_date;

ALTER TABLE medications DROP COLUMN IF EXISTS deleted_at;
