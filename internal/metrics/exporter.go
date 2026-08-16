package metrics

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
)

// Source supplies the state to export. Declared here, in the consumer, and
// satisfied by the service layer's snapshot service.
type Source interface {
	Users(ctx context.Context) ([]*domain.User, error)
	Snapshot(ctx context.Context, u *domain.User) (domain.Snapshot, error)
}

// Exporter samples every user's state on a timer and pushes it as gauges.
//
// Sampling state beats emitting an event per action: the series survives a
// restart, a missed push loses one sample instead of a permanent counter
// offset, and Grafana can graph "weight now" without a rate() over a counter
// that resets with the process.
type Exporter struct {
	client *Client
	source Source
	log    *slog.Logger
}

// NewExporter builds an exporter. It returns nil when metrics are disabled.
func NewExporter(client *Client, source Source, log *slog.Logger) *Exporter {
	if client == nil {
		return nil
	}
	return &Exporter{client: client, source: source, log: log}
}

// Export pushes one sample per user.
func (e *Exporter) Export(ctx context.Context) error {
	if e == nil {
		return nil
	}
	users, err := e.source.Users(ctx)
	if err != nil {
		return err
	}

	now := time.Now()
	var samples []Sample

	for _, u := range users {
		snap, err := e.source.Snapshot(ctx, u)
		if err != nil {
			e.log.Warn("could not snapshot a user for metrics", "user_id", u.ID, "error", err)
			continue
		}
		labels := map[string]string{"tg_id": strconv.FormatInt(u.TelegramID, 10)}
		add := func(name string, value float64, extra map[string]string) {
			l := map[string]string{}
			for k, v := range labels {
				l[k] = v
			}
			for k, v := range extra {
				l[k] = v
			}
			samples = append(samples, Sample{Name: name, Value: value, Labels: l, At: now})
		}

		if snap.WeightKg != nil {
			add("healthbot_weight_kg", *snap.WeightKg, nil)
		}
		if snap.WeightMA7Kg != nil {
			add("healthbot_weight_ma7_kg", *snap.WeightMA7Kg, nil)
		}
		add("healthbot_calories_today", float64(snap.CaloriesToday), nil)
		add("healthbot_protein_today_g", snap.ProteinToday, nil)
		add("healthbot_carbs_today_g", snap.CarbsToday, nil)
		add("healthbot_fat_today_g", snap.FatToday, nil)
		if snap.CalorieLimit != nil {
			add("healthbot_calorie_limit", float64(*snap.CalorieLimit), nil)
		}
		add("healthbot_fast_active", boolGauge(snap.FastActive), nil)
		add("healthbot_fast_duration_hours", snap.FastHours, nil)
		add("healthbot_medication_adherence_percent", snap.AdherenceRate, nil)
		for part, value := range snap.Measurements {
			add("healthbot_body_measurement_cm", value, map[string]string{"part": part})
		}
	}

	e.client.Push(ctx, samples...)
	return nil
}

func boolGauge(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
