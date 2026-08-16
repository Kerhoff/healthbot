package handlers

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/service"
)

// fastStart begins a session. With no explicit goal it offers the presets
// rather than silently starting an open-ended fast.
func (h *Handler) fastStart(c tele.Context) error {
	u := userFrom(c)
	h.Sessions.Clear(c.Sender().ID)

	var payload string
	if m := c.Message(); m != nil {
		payload = strings.TrimSpace(m.Payload)
	}

	if payload == "" && u.DefaultFastHours == nil {
		if active, err := h.Fasting.Status(reqCtx(c), u); err == nil {
			return c.Send("You are already fasting.\n\n"+
				formatFastStatus(active, time.Now(), u.Loc()), fastingMenu())
		}
		return c.Send("Pick a protocol:", fastPresetPicker())
	}

	var target *float64
	if payload != "" {
		hours, ok := parseNumber(payload)
		if !ok {
			return c.Send("⚠️ Give the goal in hours, for example /fast 16.")
		}
		target = &hours
	}
	return h.startFast(c, target, fastingMenu())
}

// fastPreset starts a session from the inline protocol picker.
func (h *Handler) fastPreset(c tele.Context) error {
	if err := respond(c, ""); err != nil {
		return err
	}
	key := c.Data()

	var target *float64
	if key != "none" {
		preset, ok := domain.PresetByKey(key)
		if !ok {
			return c.Send("Unknown protocol.")
		}
		hours := preset.Hours
		target = &hours
	}
	return h.startFast(c, target, fastingMenu())
}

func (h *Handler) startFast(c tele.Context, target *float64, markup *tele.ReplyMarkup) error {
	u := userFrom(c)

	f, err := h.Fasting.Start(reqCtx(c), u, target)
	if errors.Is(err, service.ErrAlreadyFasting) {
		active, statusErr := h.Fasting.Status(reqCtx(c), u)
		if statusErr != nil {
			return c.Send("You already have a fast running.", markup)
		}
		return c.Send("You are already fasting.\n\n"+
			formatFastStatus(active, time.Now(), u.Loc()), markup)
	}
	if err != nil {
		return h.fail(c, err, "Could not start the fast. Please try again.")
	}

	msg := fmt.Sprintf("▶️ Fast started at %s.", f.StartedAt.In(u.Loc()).Format("15:04"))
	if f.TargetHours != nil {
		until := f.StartedAt.Add(time.Duration(*f.TargetHours * float64(time.Hour)))
		msg += fmt.Sprintf("\nGoal %.0fh — until %s.", *f.TargetHours, until.In(u.Loc()).Format("15:04 on 2 Jan"))
	} else {
		msg += "\nNo goal set."
	}
	return c.Send(msg, markup)
}

func (h *Handler) fastStop(c tele.Context) error {
	u := userFrom(c)

	f, err := h.Fasting.Stop(reqCtx(c), u)
	if errors.Is(err, service.ErrNotFasting) {
		return c.Send("You are not fasting right now.", fastingMenu())
	}
	if err != nil {
		return h.fail(c, err, "Could not end the fast. Please try again.")
	}

	elapsed := f.Elapsed(time.Now())
	msg := fmt.Sprintf("⏹ Fast ended after %s (%.1fh).", domain.FormatDuration(elapsed), elapsed.Hours())
	if f.TargetHours != nil {
		if elapsed.Hours() >= *f.TargetHours {
			msg += fmt.Sprintf("\n🎉 Goal of %.0fh reached.", *f.TargetHours)
		} else {
			short := time.Duration((*f.TargetHours - elapsed.Hours()) * float64(time.Hour))
			msg += fmt.Sprintf("\n%s short of the %.0fh goal.", domain.FormatDuration(short), *f.TargetHours)
		}
	}
	return c.Send(msg, fastingMenu())
}

func (h *Handler) fastStatus(c tele.Context) error {
	u := userFrom(c)

	f, err := h.Fasting.Status(reqCtx(c), u)
	if errors.Is(err, service.ErrNotFasting) {
		return c.Send("Not fasting right now.", fastingMenu())
	}
	if err != nil {
		return h.fail(c, err, "Could not read the status. Please try again.")
	}
	return c.Send(formatFastStatus(f, time.Now(), u.Loc()), fastingMenu())
}
