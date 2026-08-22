package handlers

import (
	"strconv"
	"strings"

	tele "gopkg.in/telebot.v3"
)

func (h *Handler) statsMenu(c tele.Context) error {
	h.Sessions.Clear(c.Sender().ID)

	// "/stats 30" skips the picker.
	if m := c.Message(); m != nil {
		if payload := strings.TrimSpace(m.Payload); payload != "" {
			if days, err := strconv.Atoi(payload); err == nil {
				return h.sendReport(c, days)
			}
		}
	}
	return c.Send("Pick a period:", statsRangePicker())
}

func (h *Handler) statsShow(c tele.Context) error {
	if err := respond(c, ""); err != nil {
		return err
	}
	days, err := strconv.Atoi(c.Data())
	if err != nil {
		return c.Send("Unknown period.")
	}
	return h.sendReport(c, days)
}

func (h *Handler) sendReport(c tele.Context, days int) error {
	if days < 1 || days > 365 {
		return c.Send("⚠️ Pick a period between 1 and 365 days.")
	}
	report, err := h.Stats.Build(reqCtx(c), userFrom(c), days)
	if err != nil {
		return h.fail(c, err, "Could not build the report. Please try again.")
	}
	return c.Send(formatReport(report), mainMenu())
}
