package handlers

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/kerhoff/healthbot/internal/service"
)

func (h *Handler) weightPrompt(c tele.Context) error {
	h.Sessions.Set(c.Sender().ID, StateWeightInput, nil)
	return c.Send("Enter your weight in kg, for example 75.4:", cancelMenu())
}

// weightCommand handles "/weight 75.4", falling back to the prompt when no
// value was supplied.
func (h *Handler) weightCommand(c tele.Context) error {
	payload := strings.TrimSpace(c.Message().Payload)
	if payload == "" {
		return h.weightPrompt(c)
	}
	return h.logWeight(c, payload, weightMenu())
}

// weightInput handles the prompted value. On a bad value the session is kept so
// the user can simply type again — the previous implementation cleared it and
// left the user typing into a dead prompt.
func (h *Handler) weightInput(c tele.Context, _ Session) error {
	return h.logWeight(c, c.Text(), weightMenu())
}

func (h *Handler) logWeight(c tele.Context, input string, markup *tele.ReplyMarkup) error {
	u := userFrom(c)

	kg, ok := parseNumber(input)
	if !ok {
		return c.Send("⚠️ That is not a number. Enter your weight in kg, for example 75.4:", cancelMenu())
	}

	log, err := h.Weight.Log(reqCtx(c), u, kg, nil)
	if err != nil {
		return h.fail(c, err, "Could not save the weigh-in. Please try again.")
	}
	h.Sessions.Clear(c.Sender().ID)

	msg := fmt.Sprintf("⚖️ Logged %.1f kg at %s",
		log.WeightKg, log.RecordedAt.In(u.Loc()).Format("15:04"))

	// A comparison against the previous entry is the whole point of tracking,
	// so show it immediately rather than making the user open the trend.
	if trend, err := h.Weight.Trend(reqCtx(c), u, 7); err == nil && trend.Count > 1 {
		msg += fmt.Sprintf("\n%s over 7 days · 7-day average %.2f kg",
			signed(trend.Delta(), "kg"), trend.Points[len(trend.Points)-1].MA7)
	}
	return c.Send(msg, markup)
}

func (h *Handler) weightTrend(c tele.Context) error {
	trend, err := h.Weight.Trend(reqCtx(c), userFrom(c), 30)
	if err != nil {
		return h.fail(c, err, "Could not build the trend. Please try again.")
	}
	return c.Send(formatWeightTrend(trend), weightMenu())
}

func (h *Handler) undoLast(c tele.Context) error {
	res, err := h.Undo.UndoLast(reqCtx(c), userFrom(c))
	if err != nil {
		if errors.Is(err, service.ErrNothingToUndo) {
			return c.Send("Nothing to undo.", mainMenu())
		}
		return h.fail(c, err, "Could not undo. Please try again.")
	}
	return c.Send("↩️ Removed: "+res.Summary, mainMenu())
}

// setCalorieLimit handles "/limit 2200" and "/limit off".
func (h *Handler) setCalorieLimit(c tele.Context) error {
	u := userFrom(c)
	payload := strings.TrimSpace(c.Message().Payload)

	switch {
	case payload == "":
		if u.DailyCalorieLimit == nil {
			return c.Send("No calorie budget set. Use /limit 2200 to set one.")
		}
		return c.Send(fmt.Sprintf("Your daily budget is %d kcal. /limit off clears it.", *u.DailyCalorieLimit))
	case strings.EqualFold(payload, "off"):
		if err := h.Settings.SetCalorieLimit(reqCtx(c), u.ID, nil); err != nil {
			return h.fail(c, err, "Could not update the budget.")
		}
		return c.Send("Calorie budget cleared.")
	}

	limit, err := strconv.Atoi(payload)
	if err != nil || limit < 500 || limit > 10000 {
		return c.Send("⚠️ Give a budget between 500 and 10000 kcal, for example /limit 2200.")
	}
	if err := h.Settings.SetCalorieLimit(reqCtx(c), u.ID, &limit); err != nil {
		return h.fail(c, err, "Could not update the budget.")
	}
	return c.Send(fmt.Sprintf("🎯 Daily budget set to %d kcal.", limit))
}

// setTimezone handles "/tz Europe/Amsterdam". The zone decides when a day
// starts, so every daily total depends on it.
func (h *Handler) setTimezone(c tele.Context) error {
	u := userFrom(c)
	payload := strings.TrimSpace(c.Message().Payload)
	if payload == "" {
		return c.Send(fmt.Sprintf("Your timezone is %s. Change it with /tz Europe/Amsterdam.", u.Timezone))
	}
	if _, err := time.LoadLocation(payload); err != nil {
		return c.Send("⚠️ Unknown timezone. Use an IANA name such as Europe/Amsterdam.")
	}
	if err := h.Settings.SetTimezone(reqCtx(c), u.ID, payload); err != nil {
		return h.fail(c, err, "Could not update the timezone.")
	}
	return c.Send("🕒 Timezone set to " + payload + ". New entries will use it for day boundaries.")
}

// setFastGoal handles "/fastgoal 16" and "/fastgoal off".
func (h *Handler) setFastGoal(c tele.Context) error {
	u := userFrom(c)
	payload := strings.TrimSpace(c.Message().Payload)

	switch {
	case payload == "":
		if u.DefaultFastHours == nil {
			return c.Send("No default fasting goal set. Use /fastgoal 16 to set one.")
		}
		return c.Send(fmt.Sprintf("Your default fasting goal is %.0fh. /fastgoal off clears it.", *u.DefaultFastHours))
	case strings.EqualFold(payload, "off"):
		if err := h.Settings.SetDefaultFastHours(reqCtx(c), u.ID, nil); err != nil {
			return h.fail(c, err, "Could not update the goal.")
		}
		return c.Send("Default fasting goal cleared.")
	}

	hours, ok := parseNumber(payload)
	if !ok || hours < 1 || hours > 72 {
		return c.Send("⚠️ Give a goal between 1 and 72 hours, for example /fastgoal 16.")
	}
	if err := h.Settings.SetDefaultFastHours(reqCtx(c), u.ID, &hours); err != nil {
		return h.fail(c, err, "Could not update the goal.")
	}
	return c.Send(fmt.Sprintf("🎯 Default fasting goal set to %.0fh.", hours))
}
