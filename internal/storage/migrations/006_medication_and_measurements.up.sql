-- Medication and body-measurement logs are brought under the same rules as the
-- rest: local calendar day, soft delete, and a real uniqueness guarantee for
-- reminder rows instead of an approximate "within one minute" lookup.

ALTER TABLE medications
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

ALTER TABLE medication_logs
    ADD COLUMN IF NOT EXISTS local_date    DATE,
    ADD COLUMN IF NOT EXISTS snoozed_until TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS deleted_at    TIMESTAMPTZ;

UPDATE medication_logs ml
   SET local_date = (ml.scheduled_at AT TIME ZONE u.timezone)::date
  FROM users u
 WHERE u.id = ml.user_id
   AND ml.local_date IS NULL;

ALTER TABLE medication_logs ALTER COLUMN local_date SET NOT NULL;

-- Snoozing used to overwrite scheduled_at, which destroyed the original
-- schedule and defeated duplicate detection. Keep the schedule immutable and
-- record the deferral separately.
ALTER TABLE medication_logs DROP CONSTRAINT IF EXISTS medication_logs_snooze_after_schedule;
ALTER TABLE medication_logs
    ADD CONSTRAINT medication_logs_snooze_after_schedule
    CHECK (snoozed_until IS NULL OR snoozed_until > scheduled_at);

ALTER TABLE medication_logs DROP CONSTRAINT IF EXISTS medication_logs_not_taken_and_skipped;
ALTER TABLE medication_logs
    ADD CONSTRAINT medication_logs_not_taken_and_skipped
    CHECK (NOT (taken_at IS NOT NULL AND skipped));

-- Drop any pre-existing duplicates so the unique index below can be built.
DELETE FROM medication_logs a
      USING medication_logs b
      WHERE a.id > b.id
        AND a.medication_id = b.medication_id
        AND a.scheduled_at  = b.scheduled_at;

CREATE UNIQUE INDEX IF NOT EXISTS uq_medication_logs_slot
    ON medication_logs (medication_id, scheduled_at)
    WHERE deleted_at IS NULL;

DROP INDEX IF EXISTS idx_medication_logs_user_scheduled;
CREATE INDEX IF NOT EXISTS idx_medication_logs_user_local_date
    ON medication_logs (user_id, local_date DESC, scheduled_at)
    WHERE deleted_at IS NULL;

ALTER TABLE body_measurements
    ADD COLUMN IF NOT EXISTS local_date DATE,
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

UPDATE body_measurements bm
   SET local_date = (bm.recorded_at AT TIME ZONE u.timezone)::date
  FROM users u
 WHERE u.id = bm.user_id
   AND bm.local_date IS NULL;

ALTER TABLE body_measurements ALTER COLUMN local_date SET NOT NULL;

DROP INDEX IF EXISTS idx_body_measurements_user_recorded;
CREATE INDEX IF NOT EXISTS idx_body_measurements_user_local_date
    ON body_measurements (user_id, local_date DESC, recorded_at DESC)
    WHERE deleted_at IS NULL;
