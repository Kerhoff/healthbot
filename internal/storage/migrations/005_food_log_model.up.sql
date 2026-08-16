-- Food logging model: origin of the numbers (source) and how much the model
-- trusts them (llm_confidence) are orthogonal, macros are stored per portion so
-- they can be rescaled, and the raw model response is kept for prompt debugging.

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
         WHERE table_name = 'meal_logs' AND column_name = 'ai_raw_response'
    ) AND NOT EXISTS (
        SELECT 1 FROM information_schema.columns
         WHERE table_name = 'meal_logs' AND column_name = 'llm_raw'
    ) THEN
        ALTER TABLE meal_logs RENAME COLUMN ai_raw_response TO llm_raw;
    END IF;
END $$;

ALTER TABLE meal_logs
    ADD COLUMN IF NOT EXISTS llm_raw        JSONB,
    ADD COLUMN IF NOT EXISTS source         TEXT,
    ADD COLUMN IF NOT EXISTS llm_confidence TEXT,
    ADD COLUMN IF NOT EXISTS portion_g      NUMERIC(7,1),
    ADD COLUMN IF NOT EXISTS title          TEXT,
    ADD COLUMN IF NOT EXISTS local_date     DATE,
    ADD COLUMN IF NOT EXISTS deleted_at     TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW();

-- Legacy rows predate the split: a photo implies vision, a stored model
-- response implies text, anything else was typed in by hand.
UPDATE meal_logs
   SET source = CASE
                    WHEN photo_file_id IS NOT NULL THEN 'llm_vision'
                    WHEN llm_raw       IS NOT NULL THEN 'llm_text'
                    ELSE 'manual'
                END
 WHERE source IS NULL;

-- Legacy rows have no portion recorded; 100 g is the neutral reference the
-- macros were implicitly expressed against.
UPDATE meal_logs SET portion_g = 100 WHERE portion_g IS NULL;

UPDATE meal_logs m
   SET local_date = (m.recorded_at AT TIME ZONE u.timezone)::date
  FROM users u
 WHERE u.id = m.user_id
   AND m.local_date IS NULL;

ALTER TABLE meal_logs ALTER COLUMN source SET NOT NULL;
ALTER TABLE meal_logs ALTER COLUMN portion_g SET NOT NULL;
ALTER TABLE meal_logs ALTER COLUMN local_date SET NOT NULL;

ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_source_valid;
ALTER TABLE meal_logs
    ADD CONSTRAINT meal_logs_source_valid
    CHECK (source IN ('llm_text', 'llm_vision', 'manual'));

ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_confidence_valid;
ALTER TABLE meal_logs
    ADD CONSTRAINT meal_logs_confidence_valid
    CHECK (llm_confidence IS NULL OR llm_confidence IN ('low', 'medium', 'high'));

-- A hand-typed entry has no model confidence to report.
ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_confidence_requires_llm;
ALTER TABLE meal_logs
    ADD CONSTRAINT meal_logs_confidence_requires_llm
    CHECK (llm_confidence IS NULL OR source <> 'manual');

ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_portion_positive;
ALTER TABLE meal_logs
    ADD CONSTRAINT meal_logs_portion_positive
    CHECK (portion_g > 0 AND portion_g <= 5000);

ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_macros_nonneg;
ALTER TABLE meal_logs
    ADD CONSTRAINT meal_logs_macros_nonneg
    CHECK (
        (calories  IS NULL OR calories  BETWEEN 0 AND 20000) AND
        (protein_g IS NULL OR protein_g BETWEEN 0 AND 2000)  AND
        (carbs_g   IS NULL OR carbs_g   BETWEEN 0 AND 2000)  AND
        (fat_g     IS NULL OR fat_g     BETWEEN 0 AND 2000)
    );

ALTER TABLE meal_logs DROP CONSTRAINT IF EXISTS meal_logs_meal_type_valid;
ALTER TABLE meal_logs
    ADD CONSTRAINT meal_logs_meal_type_valid
    CHECK (meal_type IN ('breakfast', 'lunch', 'dinner', 'snack'));

DROP INDEX IF EXISTS idx_meal_logs_user_recorded_confirmed;
CREATE INDEX IF NOT EXISTS idx_meal_logs_user_local_date
    ON meal_logs (user_id, local_date DESC, recorded_at)
    WHERE deleted_at IS NULL AND confirmed = TRUE;

-- Pending (unconfirmed) rows are looked up by id on every callback press.
CREATE INDEX IF NOT EXISTS idx_meal_logs_user_pending
    ON meal_logs (user_id, created_at DESC)
    WHERE deleted_at IS NULL AND confirmed = FALSE;
