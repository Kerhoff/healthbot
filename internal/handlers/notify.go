package handlers

import (
	"fmt"

	tele "gopkg.in/telebot.v3"

	"github.com/kerhoff/healthbot/internal/domain"
)

// recipient addresses a user by their Telegram id. Scheduled messages have no
// incoming update to reply to, so the chat has to be named explicitly.
type recipient int64

func (r recipient) Recipient() string { return fmt.Sprintf("%d", int64(r)) }

// NotifyFastAbandoned tells the user a forgotten session was closed. Saying so
// matters: the session is excluded from statistics, and silently dropping it
// would look like lost data.
func (h *Handler) NotifyFastAbandoned(u *domain.User, f *domain.FastSession) error {
	msg := fmt.Sprintf(
		"⏱ Your fast from %s was still open after %s, so I closed it as abandoned.\n"+
			"It is not counted in your statistics. Start a new one when you are ready.",
		f.StartedAt.In(u.Loc()).Format("15:04 on 2 Jan"),
		domain.FormatDuration(f.Elapsed(*f.EndedAt)))

	_, err := h.Bot.Send(recipient(u.TelegramID), msg, fastingMenu())
	return err
}

// NotifyDoseDue sends a medication reminder with its answer buttons.
func (h *Handler) NotifyDoseDue(u *domain.User, dose *domain.MedicationLog) error {
	msg := fmt.Sprintf("💊 Time for %s %s (scheduled %s).",
		dose.MedName,
		domain.FormatDose(dose.MedDosage, dose.MedUnit),
		dose.ScheduledAt.In(u.Loc()).Format("15:04"))

	_, err := h.Bot.Send(recipient(u.TelegramID), msg, doseCard(dose.ID))
	return err
}

// compile-time check that the Telegram layer satisfies the scheduler's needs.
var _ interface {
	NotifyFastAbandoned(*domain.User, *domain.FastSession) error
	NotifyDoseDue(*domain.User, *domain.MedicationLog) error
} = (*Handler)(nil)

// Recipient is exported for tests that need to address a chat directly.
var _ tele.Recipient = recipient(0)
