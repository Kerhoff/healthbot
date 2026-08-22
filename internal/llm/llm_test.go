package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"

	"github.com/kerhoff/healthbot/internal/config"
	"github.com/kerhoff/healthbot/internal/domain"
)

// TestSchemaSatisfiesStrictMode checks the two rules OpenAI enforces for
// strict structured output: every property must be required, and additional
// properties must be forbidden. Getting this wrong fails at request time, in
// production, for every single call.
func TestSchemaSatisfiesStrictMode(t *testing.T) {
	var parsed struct {
		Type                 string                     `json:"type"`
		Properties           map[string]json.RawMessage `json:"properties"`
		Required             []string                   `json:"required"`
		AdditionalProperties *bool                      `json:"additionalProperties"`
	}
	if err := json.Unmarshal(schema, &parsed); err != nil {
		t.Fatalf("the schema is not valid JSON: %v", err)
	}

	if parsed.Type != "object" {
		t.Errorf("type = %q, want object", parsed.Type)
	}
	if parsed.AdditionalProperties == nil || *parsed.AdditionalProperties {
		t.Error("additionalProperties must be present and false for strict mode")
	}

	required := map[string]bool{}
	for _, name := range parsed.Required {
		required[name] = true
	}
	for name := range parsed.Properties {
		if !required[name] {
			t.Errorf("property %q is not listed in required, which strict mode rejects", name)
		}
	}
	if len(parsed.Required) != len(parsed.Properties) {
		t.Errorf("required lists %d names for %d properties", len(parsed.Required), len(parsed.Properties))
	}
}

// TestSchemaMatchesTheDecodedStruct guards the schema and the Go struct
// drifting apart, which strict mode would then reject at runtime.
func TestSchemaMatchesTheDecodedStruct(t *testing.T) {
	var parsed struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(schema, &parsed); err != nil {
		t.Fatalf("schema: %v", err)
	}

	sample := map[string]any{
		"title": "x", "portion_g": 1.0, "calories": 1,
		"protein_g": 1.0, "carbs_g": 1.0, "fat_g": 1.0, "confidence": "low",
	}
	for name := range parsed.Properties {
		if _, ok := sample[name]; !ok {
			t.Errorf("schema property %q has no counterpart in the response struct", name)
		}
	}

	body, err := json.Marshal(sample)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var r response
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatalf("the response struct cannot decode a schema-shaped payload: %v", err)
	}
	if r.Title != "x" || r.PortionG != 1 || r.Confidence != "low" {
		t.Errorf("decoded = %+v, want the sample values", r)
	}
}

func TestParse(t *testing.T) {
	est, err := parse(`{"title":"Oatmeal","portion_g":250,"calories":320,
		"protein_g":12.5,"carbs_g":54,"fat_g":6,"confidence":"high"}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	if est.Title != "Oatmeal" || est.PortionG != 250 || est.Calories != 320 {
		t.Errorf("estimate = %+v, want the parsed values", est)
	}
	if est.Confidence != domain.ConfidenceHigh {
		t.Errorf("Confidence = %s, want high", est.Confidence)
	}
	if len(est.Raw) == 0 {
		t.Error("Raw must retain the verbatim response for prompt debugging")
	}
}

func TestParseRejectsANonPositivePortion(t *testing.T) {
	// Macros stored per portion are meaningless without a portion, and a zero
	// would make every later rescale a division by zero.
	for _, portion := range []string{"0", "-10"} {
		_, err := parse(`{"title":"x","portion_g":` + portion + `,"calories":10,
			"protein_g":0,"carbs_g":0,"fat_g":0,"confidence":"low"}`)
		if err == nil {
			t.Errorf("parse accepted portion_g = %s", portion)
		}
	}
}

func TestParseRejectsMalformedJSON(t *testing.T) {
	if _, err := parse("```json\n{\"title\":\"x\"}\n```"); err == nil {
		t.Error("parse accepted a markdown-fenced response")
	}
}

func TestParseFallsBackOnAnUnknownConfidence(t *testing.T) {
	est, err := parse(`{"title":"x","portion_g":100,"calories":10,
		"protein_g":0,"carbs_g":0,"fat_g":0,"confidence":"probably"}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if est.Confidence != domain.ConfidenceLow {
		t.Errorf("Confidence = %s, want the cautious fallback low", est.Confidence)
	}
}

func TestRetryable(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"rate limited", &openai.APIError{HTTPStatusCode: http.StatusTooManyRequests}, true},
		{"server error", &openai.APIError{HTTPStatusCode: http.StatusBadGateway}, true},
		{"bad request", &openai.APIError{HTTPStatusCode: http.StatusBadRequest}, false},
		{"unauthorised", &openai.APIError{HTTPStatusCode: http.StatusUnauthorized}, false},
		{"timeout", context.DeadlineExceeded, true},
		{"anything else", errors.New("boom"), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := retryable(tc.err); got != tc.want {
				t.Errorf("retryable(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// TestNilClientDegradesGracefully: without an API key the bot must still run,
// answering that estimation is unavailable rather than crashing.
func TestNilClientDegradesGracefully(t *testing.T) {
	var c *Client

	if c.Available() {
		t.Error("a nil client must not report itself as available")
	}
	if _, err := c.EstimateFromText(context.Background(), "meal"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("EstimateFromText error = %v, want ErrUnavailable", err)
	}
	if _, err := c.EstimateFromImage(context.Background(), []byte("x"), ""); !errors.Is(err, ErrUnavailable) {
		t.Errorf("EstimateFromImage error = %v, want ErrUnavailable", err)
	}
}

func TestImageSizeLimit(t *testing.T) {
	c := &Client{
		api:   openai.NewClient("test"),
		cfg:   configWithImageLimit(1),
		sleep: func(context.Context, time.Duration) error { return nil },
	}

	_, err := c.EstimateFromImage(context.Background(), make([]byte, 2<<20), "")
	if !errors.Is(err, ErrImageTooLarge) {
		t.Errorf("error = %v, want ErrImageTooLarge", err)
	}
}

func configWithImageLimit(mb int) config.LLMConfig {
	return config.LLMConfig{
		APIKey:      "test",
		TextModel:   "text",
		VisionModel: "vision",
		Timeout:     time.Second,
		MaxRetries:  0,
		MaxImageMB:  mb,
	}
}
