// Package llm turns a description or a photo of a meal into a macro estimate.
//
// The model is asked for a strict JSON schema rather than free text: the
// previous implementation asked politely for JSON in the system prompt and then
// ran json.Unmarshal over whatever came back, which broke the moment the model
// wrapped its answer in a markdown fence.
package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	openai "github.com/sashabaranov/go-openai"

	"github.com/kerhoff/healthbot/internal/config"
	"github.com/kerhoff/healthbot/internal/domain"
)

// ErrUnavailable means no estimate could be produced. Callers are expected to
// degrade gracefully — offering manual entry — rather than failing the update.
var ErrUnavailable = errors.New("nutrition estimation is unavailable")

// ErrImageTooLarge means the photo exceeded the configured upload budget.
var ErrImageTooLarge = errors.New("image is too large to analyse")

// response mirrors the JSON schema below. Field names and the schema must stay
// in step; strict mode rejects any mismatch at the API boundary.
type response struct {
	Title      string  `json:"title"`
	PortionG   float64 `json:"portion_g"`
	Calories   int     `json:"calories"`
	ProteinG   float64 `json:"protein_g"`
	CarbsG     float64 `json:"carbs_g"`
	FatG       float64 `json:"fat_g"`
	Confidence string  `json:"confidence"`
}

// schema is the response_format contract. strict mode requires every property
// to be listed in "required" and additionalProperties to be false.
var schema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "title":      {"type": "string",  "description": "Short name of the dish, in the language the user used"},
    "portion_g":  {"type": "number",  "description": "Estimated portion weight in grams"},
    "calories":   {"type": "integer", "description": "Total kcal for the whole portion"},
    "protein_g":  {"type": "number",  "description": "Protein in grams for the whole portion"},
    "carbs_g":    {"type": "number",  "description": "Carbohydrates in grams for the whole portion"},
    "fat_g":      {"type": "number",  "description": "Fat in grams for the whole portion"},
    "confidence": {"type": "string",  "enum": ["low", "medium", "high"],
                   "description": "How reliable this estimate is"}
  },
  "required": ["title", "portion_g", "calories", "protein_g", "carbs_g", "fat_g", "confidence"],
  "additionalProperties": false
}`)

const systemPrompt = `You estimate the nutritional content of meals.
Report macros for the WHOLE portion you estimate, and state that portion's
weight in grams. Be explicit about uncertainty: use "low" confidence when the
description or photo leaves the portion size or preparation method ambiguous,
"high" only when both are unmistakable. Answer in the same language the user
used for the dish name.`

// Client calls the model. It is safe for concurrent use.
type Client struct {
	api *openai.Client
	cfg config.LLMConfig
	log *slog.Logger
	// sleep is overridable so tests do not wait for real backoff.
	sleep func(context.Context, time.Duration) error
}

// New builds a client. It returns nil when no API key is configured, and every
// method tolerates a nil receiver by reporting ErrUnavailable — that is what
// keeps the bot usable without an OpenAI key.
func New(cfg config.LLMConfig, log *slog.Logger) *Client {
	if !cfg.Enabled() {
		return nil
	}
	oc := openai.DefaultConfig(cfg.APIKey)
	if cfg.BaseURL != "" {
		oc.BaseURL = cfg.BaseURL
	}
	oc.HTTPClient = &http.Client{Timeout: cfg.Timeout}
	return &Client{
		api:   openai.NewClientWithConfig(oc),
		cfg:   cfg,
		log:   log,
		sleep: sleepCtx,
	}
}

// Available reports whether estimation can be attempted at all.
func (c *Client) Available() bool { return c != nil && c.api != nil }

// EstimateFromText estimates macros for a free-text description such as
// "овсянка 60 г с бананом".
func (c *Client) EstimateFromText(ctx context.Context, description string) (*domain.Estimate, error) {
	if !c.Available() {
		return nil, ErrUnavailable
	}
	return c.complete(ctx, c.cfg.TextModel, []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleSystem, Content: systemPrompt},
		{Role: openai.ChatMessageRoleUser, Content: description},
	})
}

// EstimateFromImage estimates macros for a photo. The caption, when present, is
// passed along as an extra hint.
func (c *Client) EstimateFromImage(ctx context.Context, jpeg []byte, caption string) (*domain.Estimate, error) {
	if !c.Available() {
		return nil, ErrUnavailable
	}
	if len(jpeg) > c.cfg.MaxImageMB*1024*1024 {
		return nil, fmt.Errorf("%w: %d bytes", ErrImageTooLarge, len(jpeg))
	}

	hint := "Estimate the macros of this meal."
	if strings.TrimSpace(caption) != "" {
		hint = "Estimate the macros of this meal. The user adds: " + caption
	}

	return c.complete(ctx, c.cfg.VisionModel, []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleSystem, Content: systemPrompt},
		{
			Role: openai.ChatMessageRoleUser,
			MultiContent: []openai.ChatMessagePart{
				{
					Type: openai.ChatMessagePartTypeImageURL,
					ImageURL: &openai.ChatMessageImageURL{
						URL:    "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpeg),
						Detail: openai.ImageURLDetailAuto,
					},
				},
				{Type: openai.ChatMessagePartTypeText, Text: hint},
			},
		},
	})
}

// complete runs one request with bounded retries. Only transient failures are
// retried; a malformed request would fail identically every time.
func (c *Client) complete(ctx context.Context, model string, msgs []openai.ChatCompletionMessage) (*domain.Estimate, error) {
	req := openai.ChatCompletionRequest{
		Model:    model,
		Messages: msgs,
		ResponseFormat: &openai.ChatCompletionResponseFormat{
			Type: openai.ChatCompletionResponseFormatTypeJSONSchema,
			JSONSchema: &openai.ChatCompletionResponseFormatJSONSchema{
				Name:   "nutrition_estimate",
				Schema: schema,
				Strict: true,
			},
		},
	}

	var lastErr error
	for attempt := 0; attempt <= c.cfg.MaxRetries; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(math.Pow(2, float64(attempt-1))) * time.Second
			if err := c.sleep(ctx, backoff); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
			}
		}

		attemptCtx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
		resp, err := c.api.CreateChatCompletion(attemptCtx, req)
		cancel()

		if err != nil {
			lastErr = err
			if !retryable(err) || ctx.Err() != nil {
				break
			}
			c.log.Warn("llm request failed, retrying",
				"model", model, "attempt", attempt+1, "error", err)
			continue
		}
		if len(resp.Choices) == 0 {
			lastErr = errors.New("model returned no choices")
			continue
		}

		est, err := parse(resp.Choices[0].Message.Content)
		if err != nil {
			// Strict mode makes this close to impossible; if it happens the
			// contract drifted and retrying will not help.
			lastErr = err
			break
		}
		return est, nil
	}

	c.log.Error("llm estimation failed", "model", model, "error", lastErr)
	return nil, fmt.Errorf("%w: %v", ErrUnavailable, lastErr)
}

func parse(content string) (*domain.Estimate, error) {
	raw := []byte(content)
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("decode model response: %w", err)
	}
	if r.PortionG <= 0 {
		return nil, fmt.Errorf("model returned a non-positive portion: %v", r.PortionG)
	}

	confidence := domain.Confidence(r.Confidence)
	if !confidence.Valid() {
		confidence = domain.ConfidenceLow
	}

	return &domain.Estimate{
		Title:      strings.TrimSpace(r.Title),
		PortionG:   r.PortionG,
		Calories:   r.Calories,
		ProteinG:   r.ProteinG,
		CarbsG:     r.CarbsG,
		FatG:       r.FatG,
		Confidence: confidence,
		Raw:        raw,
	}, nil
}

// retryable reports whether an error is worth another attempt: rate limits,
// server-side faults and transport failures are, a rejected request is not.
func retryable(err error) bool {
	var apiErr *openai.APIError
	if errors.As(err, &apiErr) {
		return apiErr.HTTPStatusCode == http.StatusTooManyRequests ||
			apiErr.HTTPStatusCode >= http.StatusInternalServerError
	}
	var reqErr *openai.RequestError
	if errors.As(err, &reqErr) {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
