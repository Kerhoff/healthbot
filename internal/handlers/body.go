package handlers

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	tele "gopkg.in/telebot.v3"

	"github.com/kerhoff/healthbot/internal/service"
)

// measurementSteps drives the tape-measure wizard. Every part is optional:
// skipping one records the rest rather than losing the whole set.
var measurementSteps = []struct {
	state  chatState
	key    string
	prompt string
	next   chatState
}{
	{stateMeasureChest, "chest", "Waist in cm:", stateMeasureWaist},
	{stateMeasureWaist, "waist", "Hips in cm:", stateMeasureHips},
	{stateMeasureHips, "hips", "Bicep in cm:", stateMeasureBicep},
	{stateMeasureBicep, "bicep", "Thigh in cm:", stateMeasureThigh},
	{stateMeasureThigh, "thigh", "", stateIdle},
}

func (h *Handler) bodyStart(c tele.Context) error {
	h.Sessions.Set(c.Sender().ID, stateMeasureChest, nil)
	return c.Send("Chest in cm (or “"+labelSkip+"”):", skipCancelMenu())
}

func (h *Handler) bodyStep(c tele.Context, sess Session) error {
	userID := c.Sender().ID
	data := sess.Data
	input := strings.TrimSpace(c.Text())

	for _, step := range measurementSteps {
		if sess.State != step.state {
			continue
		}

		if !isSkip(input) {
			v, ok := parseNumber(input)
			if !ok {
				return c.Send("⚠️ Enter a number in cm, or skip:", skipCancelMenu())
			}
			data[step.key] = strconv.FormatFloat(v, 'f', -1, 64)
		}

		if step.next != stateIdle {
			h.Sessions.Set(userID, step.next, data)
			return c.Send(step.prompt+" (or “"+labelSkip+"”)", skipCancelMenu())
		}
		return h.saveMeasurements(c, data)
	}
	return nil
}

func (h *Handler) saveMeasurements(c tele.Context, data map[string]string) error {
	u := userFrom(c)

	in := service.MeasurementInput{
		Chest: optionalNumber(data, "chest"),
		Waist: optionalNumber(data, "waist"),
		Hips:  optionalNumber(data, "hips"),
		Bicep: optionalNumber(data, "bicep"),
		Thigh: optionalNumber(data, "thigh"),
	}
	if in.Empty() {
		h.Sessions.Clear(c.Sender().ID)
		return c.Send("Nothing was measured, so nothing was saved.", bodyMenu())
	}

	m, err := h.Measurements.Save(reqCtx(c), u, in)
	if err != nil {
		return h.fail(c, err, "Could not save the measurements. Please try again.")
	}
	h.Sessions.Clear(c.Sender().ID)

	var b strings.Builder
	b.WriteString("📏 Saved\n\n")
	for _, p := range m.Parts() {
		fmt.Fprintf(&b, "%s: %.1f cm\n", p.Name, p.Value)
	}
	return c.Send(b.String(), bodyMenu())
}

func (h *Handler) bodyLast(c tele.Context) error {
	u := userFrom(c)

	m, err := h.Measurements.Latest(reqCtx(c), u)
	if errors.Is(err, service.ErrNotFound) {
		return c.Send("No measurements recorded yet.", bodyMenu())
	}
	if err != nil {
		return h.fail(c, err, "Could not load the measurements.")
	}

	var b strings.Builder
	fmt.Fprintf(&b, "📏 Measured on %s\n\n", m.RecordedAt.In(u.Loc()).Format("2 Jan"))
	for _, p := range m.Parts() {
		fmt.Fprintf(&b, "%s: %.1f cm\n", p.Name, p.Value)
	}

	if deltas, err := h.Measurements.Deltas(reqCtx(c), u, 90); err == nil && len(deltas) > 0 {
		b.WriteString("\nChange over 90 days\n")
		for _, part := range []string{"chest", "waist", "hips", "bicep", "thigh"} {
			if v, ok := deltas[part]; ok {
				fmt.Fprintf(&b, "%s: %s\n", part, signed(v[1]-v[0], "cm"))
			}
		}
	}
	return c.Send(b.String(), bodyMenu())
}

func isSkip(input string) bool {
	return strings.EqualFold(input, labelSkip) ||
		strings.EqualFold(input, "skip") || input == "-"
}

func optionalNumber(data map[string]string, key string) *float64 {
	raw, ok := data[key]
	if !ok {
		return nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil
	}
	return &v
}
