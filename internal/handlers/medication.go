package handlers

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	tele "gopkg.in/telebot.v3"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/service"
)

func (h *Handler) medPending(c tele.Context) error {
	u := userFrom(c)
	doses, err := h.Medication.Pending(reqCtx(c), u)
	if err != nil {
		return h.fail(c, err, "Could not load the doses.")
	}
	if len(doses) == 0 {
		return c.Send("Nothing due right now.", medsMenu())
	}
	return c.Send("Doses waiting for an answer:", pendingDoseList(doses))
}

func (h *Handler) medSchedule(c tele.Context) error {
	u := userFrom(c)
	doses, err := h.Medication.DaySchedule(reqCtx(c), u)
	if err != nil {
		return h.fail(c, err, "Could not load the schedule.")
	}
	if len(doses) == 0 {
		return c.Send("Nothing scheduled today.", medsMenu())
	}

	var b strings.Builder
	b.WriteString("📋 Today's doses\n\n")
	for _, d := range doses {
		status := "⏳ pending"
		switch {
		case d.TakenAt != nil:
			status = "✅ taken at " + d.TakenAt.In(u.Loc()).Format("15:04")
		case d.Skipped:
			status = "⏭ skipped"
		case d.SnoozedUntil != nil:
			status = "⏰ snoozed until " + d.SnoozedUntil.In(u.Loc()).Format("15:04")
		}
		fmt.Fprintf(&b, "· %s — %s\n", d.Label(u.Loc()), status)
	}
	return c.Send(b.String(), medsMenu())
}

func (h *Handler) medManage(c tele.Context) error {
	u := userFrom(c)
	meds, err := h.Medication.List(reqCtx(c), u)
	if err != nil {
		return h.fail(c, err, "Could not load your medications.")
	}
	if len(meds) == 0 {
		return h.medAddStart(c)
	}

	var b strings.Builder
	b.WriteString("💊 Active medications\n\n")
	for _, m := range meds {
		fmt.Fprintf(&b, "· %s %s (%s) at %s\n",
			m.Name, domain.FormatDose(m.Dosage, m.Unit), m.Frequency, strings.Join(m.Times, ", "))
	}
	return c.Send(b.String(), medManageList(meds))
}

func (h *Handler) medTake(c tele.Context) error {
	return h.medAction(c, "Taken", func(u *domain.User, id int64) (string, error) {
		if err := h.Medication.Take(reqCtx(c), u, id); err != nil {
			return "", err
		}
		return "✅ Recorded as taken.", nil
	})
}

func (h *Handler) medSnooze(c tele.Context) error {
	return h.medAction(c, "Snoozed", func(u *domain.User, id int64) (string, error) {
		until, err := h.Medication.Snooze(reqCtx(c), u, id)
		if err != nil {
			return "", err
		}
		return "⏰ I will remind you again at " + until.In(u.Loc()).Format("15:04") + ".", nil
	})
}

func (h *Handler) medSkip(c tele.Context) error {
	return h.medAction(c, "Skipped", func(u *domain.User, id int64) (string, error) {
		if err := h.Medication.Skip(reqCtx(c), u, id); err != nil {
			return "", err
		}
		return "⏭ Recorded as skipped.", nil
	})
}

// medAction runs one dose callback and rewrites the card with the outcome, so
// the buttons cannot be pressed twice for the same dose.
func (h *Handler) medAction(c tele.Context, ack string, run func(*domain.User, int64) (string, error)) error {
	if err := respond(c, ack); err != nil {
		return err
	}
	id, err := callbackID(c)
	if err != nil {
		return c.Send("That dose is gone.")
	}

	msg, err := run(userFrom(c), id)
	if errors.Is(err, service.ErrNotFound) {
		return c.Send("That dose was already answered.")
	}
	if err != nil {
		return h.fail(c, err, "Could not record that. Please try again.")
	}
	return c.Edit(msg)
}

func (h *Handler) medDeactivate(c tele.Context) error {
	if err := respond(c, "Removed"); err != nil {
		return err
	}
	id, err := callbackID(c)
	if err != nil {
		return c.Send("That medication is gone.")
	}
	if err := h.Medication.Deactivate(reqCtx(c), userFrom(c), id); err != nil &&
		!errors.Is(err, service.ErrNotFound) {
		return h.fail(c, err, "Could not remove it.")
	}
	return c.Edit("🗑 Removed. It will not generate reminders any more.")
}

// --- add-medication wizard ---

func (h *Handler) medAddStart(c tele.Context) error {
	if c.Callback() != nil {
		if err := respond(c, ""); err != nil {
			return err
		}
	}
	h.Sessions.Set(c.Sender().ID, StateMedName, nil)
	return c.Send("Name of the medication:", cancelMenu())
}

func (h *Handler) medAddStep(c tele.Context, sess Session) error {
	userID := c.Sender().ID
	data := sess.Data
	input := strings.TrimSpace(c.Text())

	switch sess.State {
	case StateMedName:
		if input == "" {
			return c.Send("⚠️ Give the medication a name:", cancelMenu())
		}
		data["name"] = input
		h.Sessions.Set(userID, StateMedDosage, data)
		return c.Send("Dosage as a number, for example 500:", cancelMenu())

	case StateMedDosage:
		v, ok := parseNumber(input)
		if !ok || v <= 0 {
			return c.Send("⚠️ Enter the dosage as a positive number:", cancelMenu())
		}
		data["dosage"] = input
		h.Sessions.Set(userID, StateMedUnit, data)
		return c.Send("Unit:", unitMenu())

	case StateMedUnit:
		if input != "mg" && input != "ml" && input != "units" {
			return c.Send("⚠️ Pick mg, ml or units:", unitMenu())
		}
		data["unit"] = input
		h.Sessions.Set(userID, StateMedFrequency, data)
		return c.Send("How often?", frequencyMenu())

	case StateMedFrequency:
		if input != "daily" && input != "weekly" {
			return c.Send("⚠️ Pick daily or weekly:", frequencyMenu())
		}
		data["frequency"] = input
		h.Sessions.Set(userID, StateMedTimes, data)
		return c.Send("At what times? Comma-separated, for example 08:00,20:00", cancelMenu())

	case StateMedTimes:
		if _, err := service.ParseTimes(input); err != nil {
			return c.Send("⚠️ " + trimErr(err))
		}
		data["times"] = input

		med, err := h.Medication.Add(reqCtx(c), userFrom(c), service.AddMedicationInput{
			Name:      data["name"],
			Dosage:    sessionNum(data, "dosage"),
			Unit:      data["unit"],
			Frequency: data["frequency"],
			Times:     data["times"],
		})
		if err != nil {
			return h.fail(c, err, "Could not add the medication. Please try again.")
		}
		h.Sessions.Clear(userID)
		return c.Send(fmt.Sprintf("💊 %s %s added, scheduled at %s.",
			med.Name, domain.FormatDose(med.Dosage, med.Unit), strings.Join(med.Times, ", ")), medsMenu())
	}
	return nil
}

func sessionNum(data map[string]string, key string) float64 {
	v, _ := strconv.ParseFloat(strings.ReplaceAll(data[key], ",", "."), 64)
	return v
}
