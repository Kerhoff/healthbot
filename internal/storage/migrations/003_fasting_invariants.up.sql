-- Fasting sessions get an explicit lifecycle and database-enforced invariants.
-- btree_gist is required so an EXCLUDE constraint can combine a plain equality
-- test on user_id (btree) with a range overlap test (gist) in one index.
CREATE EXTENSION IF NOT EXISTS btree_gist;

ALTER TABLE fasting_logs
    ADD COLUMN IF NOT EXISTS status       TEXT,
    ADD COLUMN IF NOT EXISTS target_hours NUMERIC(4,1),
    ADD COLUMN IF NOT EXISTS local_date   DATE,
    ADD COLUMN IF NOT EXISTS deleted_at   TIMESTAMPTZ;

-- Backfill before tightening: derive the lifecycle from the legacy open/closed
-- signal, and the local day from the owning user's timezone.
UPDATE fasting_logs
   SET status = CASE WHEN ended_at IS NULL THEN 'active' ELSE 'completed' END
 WHERE status IS NULL;

UPDATE fasting_logs f
   SET local_date = (f.started_at AT TIME ZONE u.timezone)::date
  FROM users u
 WHERE u.id = f.user_id
   AND f.local_date IS NULL;

ALTER TABLE fasting_logs ALTER COLUMN status SET DEFAULT 'active';
ALTER TABLE fasting_logs ALTER COLUMN status SET NOT NULL;
ALTER TABLE fasting_logs ALTER COLUMN local_date SET NOT NULL;

ALTER TABLE fasting_logs DROP CONSTRAINT IF EXISTS fasting_logs_status_valid;
ALTER TABLE fasting_logs
    ADD CONSTRAINT fasting_logs_status_valid
    CHECK (status IN ('active', 'completed', 'abandoned'));

-- An open session is exactly an active one; closing it must set a status.
ALTER TABLE fasting_logs DROP CONSTRAINT IF EXISTS fasting_logs_open_iff_active;
ALTER TABLE fasting_logs
    ADD CONSTRAINT fasting_logs_open_iff_active
    CHECK ((status = 'active') = (ended_at IS NULL));

ALTER TABLE fasting_logs DROP CONSTRAINT IF EXISTS fasting_logs_end_after_start;
ALTER TABLE fasting_logs
    ADD CONSTRAINT fasting_logs_end_after_start
    CHECK (ended_at IS NULL OR ended_at > started_at);

ALTER TABLE fasting_logs DROP CONSTRAINT IF EXISTS fasting_logs_target_hours_sane;
ALTER TABLE fasting_logs
    ADD CONSTRAINT fasting_logs_target_hours_sane
    CHECK (target_hours IS NULL OR target_hours BETWEEN 1 AND 72);

-- At most one active session per user. Strictly speaking the EXCLUDE below
-- already implies this (two open sessions both run to 'infinity' and therefore
-- always overlap), but the partial unique index is cheaper to maintain and
-- raises a far more legible error for the common case.
CREATE UNIQUE INDEX IF NOT EXISTS uq_fasting_logs_one_active
    ON fasting_logs (user_id)
    WHERE status = 'active' AND deleted_at IS NULL;

-- No two sessions of one user may overlap in time, historical ones included.
ALTER TABLE fasting_logs DROP CONSTRAINT IF EXISTS fasting_logs_no_overlap;
ALTER TABLE fasting_logs
    ADD CONSTRAINT fasting_logs_no_overlap
    EXCLUDE USING gist (
        user_id WITH =,
        tstzrange(started_at, COALESCE(ended_at, 'infinity'::timestamptz)) WITH &&
    ) WHERE (deleted_at IS NULL);

DROP INDEX IF EXISTS idx_fasting_logs_user_started;
CREATE INDEX IF NOT EXISTS idx_fasting_logs_user_local_date
    ON fasting_logs (user_id, local_date DESC)
    WHERE deleted_at IS NULL;
