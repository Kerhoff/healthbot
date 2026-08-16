package storage

import (
	"context"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// MeasurementRepo persists tape measurements.
type MeasurementRepo struct{ q Querier }

// NewMeasurementRepo builds a measurement repository.
func NewMeasurementRepo(q Querier) *MeasurementRepo { return &MeasurementRepo{q: q} }

const measurementColumns = `id, user_id, recorded_at, local_date,
	height_cm, chest_cm, waist_cm, hips_cm, bicep_cm, thigh_cm`

func scanMeasurement(row interface{ Scan(...any) error }) (*domain.BodyMeasurement, error) {
	var m domain.BodyMeasurement
	if err := row.Scan(&m.ID, &m.UserID, &m.RecordedAt, &m.LocalDate, &m.HeightCm,
		&m.ChestCm, &m.WaistCm, &m.HipsCm, &m.BicepCm, &m.ThighCm); err != nil {
		return nil, mapErr(err)
	}
	return &m, nil
}

// Insert records a measurement set.
func (r *MeasurementRepo) Insert(ctx context.Context, m *domain.BodyMeasurement) (*domain.BodyMeasurement, error) {
	row := r.q.QueryRow(ctx, `
		INSERT INTO body_measurements (user_id, recorded_at, local_date,
			height_cm, chest_cm, waist_cm, hips_cm, bicep_cm, thigh_cm)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING `+measurementColumns,
		m.UserID, m.RecordedAt, m.LocalDate, m.HeightCm, m.ChestCm, m.WaistCm,
		m.HipsCm, m.BicepCm, m.ThighCm)
	return scanMeasurement(row)
}

// Latest returns the most recent measurement set.
func (r *MeasurementRepo) Latest(ctx context.Context, userID int64) (*domain.BodyMeasurement, error) {
	row := r.q.QueryRow(ctx, `
		SELECT `+measurementColumns+`
		  FROM body_measurements
		 WHERE user_id = $1 AND deleted_at IS NULL
		 ORDER BY recorded_at DESC
		 LIMIT 1`, userID)
	return scanMeasurement(row)
}

// SinceLocalDate lists measurement sets from a local day onwards, oldest first.
func (r *MeasurementRepo) SinceLocalDate(ctx context.Context, userID int64, from time.Time) ([]*domain.BodyMeasurement, error) {
	rows, err := r.q.Query(ctx, `
		SELECT `+measurementColumns+`
		  FROM body_measurements
		 WHERE user_id = $1 AND local_date >= $2 AND deleted_at IS NULL
		 ORDER BY recorded_at ASC`, userID, from)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []*domain.BodyMeasurement
	for rows.Next() {
		m, err := scanMeasurement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, mapErr(rows.Err())
}

// SoftDelete removes a measurement set from view.
func (r *MeasurementRepo) SoftDelete(ctx context.Context, id, userID int64) error {
	tag, err := r.q.Exec(ctx, `
		UPDATE body_measurements SET deleted_at = NOW()
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL`, id, userID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
