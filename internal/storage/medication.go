package storage

import (
	"context"
	"errors"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// MedicationRepo persists prescriptions and their dose log.
type MedicationRepo struct{ q Querier }

// NewMedicationRepo builds a medication repository.
func NewMedicationRepo(q Querier) *MedicationRepo { return &MedicationRepo{q: q} }

const medColumns = `id, user_id, name, dosage, unit, frequency, times, active, created_at`

const medLogColumns = `ml.id, ml.user_id, ml.medication_id, ml.scheduled_at, ml.local_date,
	ml.taken_at, ml.snoozed_until, ml.skipped, m.name, m.dosage, m.unit`

// Insert adds a prescription.
func (r *MedicationRepo) Insert(ctx context.Context, m *domain.Medication) (*domain.Medication, error) {
	var out domain.Medication
	err := r.q.QueryRow(ctx, `
		INSERT INTO medications (user_id, name, dosage, unit, frequency, times)
		VALUES ($1,$2,$3,$4,$5,$6)
		RETURNING `+medColumns,
		m.UserID, m.Name, m.Dosage, m.Unit, m.Frequency, m.Times,
	).Scan(&out.ID, &out.UserID, &out.Name, &out.Dosage, &out.Unit, &out.Frequency,
		&out.Times, &out.Active, &out.CreatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	return &out, nil
}

// ListActive returns the user's active prescriptions.
func (r *MedicationRepo) ListActive(ctx context.Context, userID int64) ([]*domain.Medication, error) {
	rows, err := r.q.Query(ctx, `
		SELECT `+medColumns+`
		  FROM medications
		 WHERE user_id = $1 AND active = TRUE AND deleted_at IS NULL
		 ORDER BY name`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []*domain.Medication
	for rows.Next() {
		var m domain.Medication
		if err := rows.Scan(&m.ID, &m.UserID, &m.Name, &m.Dosage, &m.Unit, &m.Frequency,
			&m.Times, &m.Active, &m.CreatedAt); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, &m)
	}
	return out, mapErr(rows.Err())
}

// Deactivate stops a prescription from generating reminders.
func (r *MedicationRepo) Deactivate(ctx context.Context, medID, userID int64) error {
	tag, err := r.q.Exec(ctx, `
		UPDATE medications SET active = FALSE
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL`, medID, userID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// InsertDose records a scheduled dose. The unique index on
// (medication_id, scheduled_at) makes this idempotent, so a reminder cannot be
// sent twice for the same slot even if the job runs twice.
func (r *MedicationRepo) InsertDose(ctx context.Context, userID, medID int64,
	scheduledAt, localDate time.Time,
) (*domain.MedicationLog, error) {
	var id int64
	err := r.q.QueryRow(ctx, `
		INSERT INTO medication_logs (user_id, medication_id, scheduled_at, local_date)
		VALUES ($1,$2,$3,$4)
		RETURNING id`, userID, medID, scheduledAt, localDate).Scan(&id)
	if err != nil {
		return nil, mapErr(err)
	}
	return r.DoseByID(ctx, id, userID)
}

// DoseByID loads one dose with its prescription details joined in.
func (r *MedicationRepo) DoseByID(ctx context.Context, id, userID int64) (*domain.MedicationLog, error) {
	row := r.q.QueryRow(ctx, `
		SELECT `+medLogColumns+`
		  FROM medication_logs ml
		  JOIN medications m ON m.id = ml.medication_id
		 WHERE ml.id = $1 AND ml.user_id = $2 AND ml.deleted_at IS NULL`, id, userID)
	return scanDose(row)
}

func scanDose(row interface{ Scan(...any) error }) (*domain.MedicationLog, error) {
	var l domain.MedicationLog
	if err := row.Scan(&l.ID, &l.UserID, &l.MedicationID, &l.ScheduledAt, &l.LocalDate,
		&l.TakenAt, &l.SnoozedUntil, &l.Skipped, &l.MedName, &l.MedDosage, &l.MedUnit); err != nil {
		return nil, mapErr(err)
	}
	return &l, nil
}

func (r *MedicationRepo) listDoses(ctx context.Context, sql string, args ...any) ([]*domain.MedicationLog, error) {
	rows, err := r.q.Query(ctx, sql, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []*domain.MedicationLog
	for rows.Next() {
		l, err := scanDose(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, mapErr(rows.Err())
}

// Pending lists doses still awaiting an answer, including snoozed ones whose
// deferral has elapsed.
func (r *MedicationRepo) Pending(ctx context.Context, userID int64, now time.Time) ([]*domain.MedicationLog, error) {
	return r.listDoses(ctx, `
		SELECT `+medLogColumns+`
		  FROM medication_logs ml
		  JOIN medications m ON m.id = ml.medication_id
		 WHERE ml.user_id = $1 AND ml.taken_at IS NULL AND ml.skipped = FALSE
		   AND ml.deleted_at IS NULL
		   AND COALESCE(ml.snoozed_until, ml.scheduled_at) <= $2
		   AND ml.scheduled_at >= $2 - INTERVAL '12 hours'
		 ORDER BY ml.scheduled_at`, userID, now)
}

// DueForReminder lists doses whose moment has arrived and that have not been
// answered, for the reminder job.
func (r *MedicationRepo) DueForReminder(ctx context.Context, userID int64, now time.Time) ([]*domain.MedicationLog, error) {
	return r.listDoses(ctx, `
		SELECT `+medLogColumns+`
		  FROM medication_logs ml
		  JOIN medications m ON m.id = ml.medication_id
		 WHERE ml.user_id = $1 AND ml.taken_at IS NULL AND ml.skipped = FALSE
		   AND ml.deleted_at IS NULL
		   AND ml.snoozed_until IS NOT NULL AND ml.snoozed_until <= $2
		 ORDER BY ml.scheduled_at`, userID, now)
}

// ListDay returns the whole schedule of one local day.
func (r *MedicationRepo) ListDay(ctx context.Context, userID int64, day time.Time) ([]*domain.MedicationLog, error) {
	return r.listDoses(ctx, `
		SELECT `+medLogColumns+`
		  FROM medication_logs ml
		  JOIN medications m ON m.id = ml.medication_id
		 WHERE ml.user_id = $1 AND ml.local_date = $2 AND ml.deleted_at IS NULL
		 ORDER BY ml.scheduled_at`, userID, day)
}

// ListSince returns doses from a local day onwards, for adherence statistics.
func (r *MedicationRepo) ListSince(ctx context.Context, userID int64, from time.Time) ([]*domain.MedicationLog, error) {
	return r.listDoses(ctx, `
		SELECT `+medLogColumns+`
		  FROM medication_logs ml
		  JOIN medications m ON m.id = ml.medication_id
		 WHERE ml.user_id = $1 AND ml.local_date >= $2 AND ml.deleted_at IS NULL
		 ORDER BY ml.scheduled_at`, userID, from)
}

// MarkTaken records that a dose was taken.
func (r *MedicationRepo) MarkTaken(ctx context.Context, id, userID int64, at time.Time) error {
	return r.updateDose(ctx, `
		UPDATE medication_logs SET taken_at = $3, snoozed_until = NULL
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL AND skipped = FALSE`, id, userID, at)
}

// Snooze defers a dose without touching scheduled_at, so the original schedule
// stays intact and duplicate detection keeps working.
func (r *MedicationRepo) Snooze(ctx context.Context, id, userID int64, until time.Time) error {
	return r.updateDose(ctx, `
		UPDATE medication_logs SET snoozed_until = $3, snoozed = TRUE
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
		   AND taken_at IS NULL AND skipped = FALSE`, id, userID, until)
}

// MarkSkipped records that a dose was deliberately not taken.
func (r *MedicationRepo) MarkSkipped(ctx context.Context, id, userID int64) error {
	return r.updateDose(ctx, `
		UPDATE medication_logs SET skipped = TRUE, snoozed_until = NULL
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL AND taken_at IS NULL`, id, userID)
}

func (r *MedicationRepo) updateDose(ctx context.Context, sql string, args ...any) error {
	tag, err := r.q.Exec(ctx, sql, args...)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// IsNotFound reports whether an error means "no such row".
func IsNotFound(err error) bool { return errors.Is(err, ErrNotFound) }
