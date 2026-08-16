// Package metrics exports health data to VictoriaMetrics.
//
// The previous implementation spoke the Pushgateway protocol (POST to
// <url>/metrics/job/<job>) while the deployment pointed at /api/v1/write, the
// Prometheus remote-write endpoint. Every push 404'd. This client uses the
// import endpoint for the Prometheus text exposition format, which is what a
// VictoriaMetrics single-node actually serves for ad-hoc pushes.
package metrics

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/kerhoff/healthbot/internal/config"
)

// Client pushes samples to VictoriaMetrics.
type Client struct {
	url    string
	user   string
	http   *http.Client
	log    *slog.Logger
	labels map[string]string
}

// Sample is one metric value with its labels.
type Sample struct {
	Name   string
	Value  float64
	Labels map[string]string
	At     time.Time
}

// New builds a client. It returns nil when no import URL is configured, and
// every method tolerates a nil receiver, so metrics stay optional.
func New(cfg config.MetricsConfig, log *slog.Logger) *Client {
	if !cfg.Enabled() {
		return nil
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &Client{
		url:  strings.TrimRight(cfg.ImportURL, "/"),
		user: cfg.UserLabel,
		http: &http.Client{Timeout: timeout},
		log:  log,
	}
}

// Push sends samples. Failures are logged and swallowed: losing a metric must
// never cost the user their entry.
func (c *Client) Push(ctx context.Context, samples ...Sample) {
	if c == nil || len(samples) == 0 {
		return
	}

	var body bytes.Buffer
	for _, s := range samples {
		labels := map[string]string{}
		for k, v := range s.Labels {
			labels[k] = v
		}
		if c.user != "" {
			labels["user"] = c.user
		}

		at := s.At
		if at.IsZero() {
			at = time.Now()
		}
		fmt.Fprintf(&body, "%s%s %g %d\n", s.Name, formatLabels(labels), s.Value, at.UnixMilli())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.url+"/api/v1/import/prometheus", &body)
	if err != nil {
		c.log.Warn("could not build the metrics request", "error", err)
		return
	}
	req.Header.Set("Content-Type", "text/plain")

	resp, err := c.http.Do(req)
	if err != nil {
		c.log.Warn("could not push metrics", "error", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 {
		c.log.Warn("metrics endpoint rejected the push", "status", resp.StatusCode)
	}
}

// formatLabels renders labels in a stable order so identical series produce
// identical lines.
func formatLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s=%q", k, labels[k])
	}
	b.WriteByte('}')
	return b.String()
}
