// Package handlers is the Telegram layer. It translates updates into service
// calls and service results into messages; it holds no business rules of its
// own.
package handlers

import (
	"context"
	"errors"
	"log/slog"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/kerhoff/healthbot/internal/service"
)

// UserSettings is the slice of user persistence the settings commands need.
type UserSettings interface {
	SetTimezone(ctx context.Context, userID int64, tz string) error
	SetCalorieLimit(ctx context.Context, userID int64, limit *int) error
	SetDefaultFastHours(ctx context.Context, userID int64, hours *float64) error
}

// Deps are everything the Telegram layer needs to do its job.
type Deps struct {
	Bot      *tele.Bot
	Log      *slog.Logger
	Sessions *SessionStore

	Weight       *service.WeightService
	Fasting      *service.FastingService
	Food         *service.FoodService
	Medication   *service.MedicationService
	Measurements *service.MeasurementService
	Stats        *service.StatsService
	Undo         *service.UndoService
	Settings     UserSettings

	// MaxPhotoBytes caps how much of a photo is read before giving up.
	MaxPhotoBytes int64
}

// Handler wires the Telegram routes.
type Handler struct {
	Deps
}

// New builds the Telegram layer.
func New(d Deps) *Handler { return &Handler{Deps: d} }

// Register installs middleware and routes. Middleware must be registered before
// routes: telebot captures the chain at registration time.
func (h *Handler) Register(base context.Context, allowed []int64, dedup *Deduplicator,
	defaultTZ string, users UserStore, timeout time.Duration,
) {
	b := h.Bot

	// Order matters. Recover only guards, it does not inspect the update;
	// Allowlist is the first step that looks at who is talking, so nothing
	// below it — user creation, database writes, and above all the model calls
	// that spend the API key — is reachable for an unknown sender.
	b.Use(
		Recover(h.Log),
		Allowlist(allowed, h.Log),
		WithContext(base, timeout),
		dedup.Middleware(),
		EnsureUser(users, defaultTZ, h.Log),
	)

	b.Handle("/start", h.start)
	b.Handle("/menu", h.start)
	b.Handle("/help", h.help)
	b.Handle("/undo", h.undoLast)

	b.Handle("/weight", h.weightCommand)
	b.Handle("/food", h.foodCommand)
	b.Handle("/fast", h.fastStart)
	b.Handle("/stopfast", h.fastStop)
	b.Handle("/status", h.fastStatus)
	b.Handle("/today", h.foodToday)
	b.Handle("/stats", h.statsMenu)

	b.Handle("/limit", h.setCalorieLimit)
	b.Handle("/tz", h.setTimezone)
	b.Handle("/fastgoal", h.setFastGoal)

	// Top-level menu.
	b.Handle(labelWeight, h.menuWeight)
	b.Handle(labelFasting, h.menuFasting)
	b.Handle(labelFood, h.menuFood)
	b.Handle(labelMeds, h.menuMeds)
	b.Handle(labelBody, h.menuBody)
	b.Handle(labelStats, h.statsMenu)
	b.Handle(labelBack, h.start)
	b.Handle(labelCancel, h.cancel)

	// Sub-menus.
	b.Handle(labelLogWeight, h.weightPrompt)
	b.Handle(labelWeightHist, h.weightTrend)
	b.Handle(labelFastStart, h.fastStart)
	b.Handle(labelFastStop, h.fastStop)
	b.Handle(labelFastStatus, h.fastStatus)
	b.Handle(labelFoodDesc, h.foodPrompt)
	b.Handle(labelFoodManual, h.foodManualStart)
	b.Handle(labelFoodToday, h.foodToday)
	b.Handle(labelMedTake, h.medPending)
	b.Handle(labelMedToday, h.medSchedule)
	b.Handle(labelMedManage, h.medManage)
	b.Handle(labelBodyLog, h.bodyStart)
	b.Handle(labelBodyLast, h.bodyLast)

	// Free-form input is routed by conversation state.
	b.Handle(tele.OnText, h.onText)
	b.Handle(tele.OnPhoto, h.onPhoto)

	// Inline callbacks.
	b.Handle(endpoint(cbFoodConfirm), h.foodConfirm)
	b.Handle(endpoint(cbFoodLess), h.foodScaleDown)
	b.Handle(endpoint(cbFoodMore), h.foodScaleUp)
	b.Handle(endpoint(cbFoodPortion), h.foodPortionPrompt)
	b.Handle(endpoint(cbFoodSlot), h.foodSlotPrompt)
	b.Handle(endpoint(cbFoodSetSlot), h.foodSetSlot)
	b.Handle(endpoint(cbFoodDelete), h.foodDiscard)

	b.Handle(endpoint(cbFastPreset), h.fastPreset)
	b.Handle(endpoint(cbStatsRange), h.statsShow)

	b.Handle(endpoint(cbMedTake), h.medTake)
	b.Handle(endpoint(cbMedSnooze), h.medSnooze)
	b.Handle(endpoint(cbMedSkip), h.medSkip)
	b.Handle(endpoint(cbMedPending), h.medTake)
	b.Handle(endpoint(cbMedOff), h.medDeactivate)
	b.Handle(endpoint(cbMedAdd), h.medAddStart)
}

func (h *Handler) start(c tele.Context) error {
	h.Sessions.Clear(c.Sender().ID)
	return c.Send("What would you like to track?", mainMenu())
}

func (h *Handler) help(c tele.Context) error {
	return c.Send(helpText, mainMenu())
}

func (h *Handler) cancel(c tele.Context) error {
	h.Sessions.Clear(c.Sender().ID)
	return c.Send("Cancelled.", mainMenu())
}

func (h *Handler) menuWeight(c tele.Context) error {
	h.Sessions.Clear(c.Sender().ID)
	return c.Send("Weight", weightMenu())
}

func (h *Handler) menuFasting(c tele.Context) error {
	h.Sessions.Clear(c.Sender().ID)
	return c.Send("Fasting", fastingMenu())
}

func (h *Handler) menuFood(c tele.Context) error {
	h.Sessions.Clear(c.Sender().ID)
	if !h.Food.EstimationAvailable() {
		return c.Send("Food\n\nEstimation is offline, so only manual entry is available.", foodMenu())
	}
	return c.Send("Food", foodMenu())
}

func (h *Handler) menuMeds(c tele.Context) error {
	h.Sessions.Clear(c.Sender().ID)
	return c.Send("Medications", medsMenu())
}

func (h *Handler) menuBody(c tele.Context) error {
	h.Sessions.Clear(c.Sender().ID)
	return c.Send("Body measurements", bodyMenu())
}

// onText dispatches free-form input according to the conversation state. Menu
// buttons are separate endpoints, so tapping one mid-wizard leaves this
// function untouched and the menu handler clears the session itself.
func (h *Handler) onText(c tele.Context) error {
	sess := h.Sessions.Get(c.Sender().ID)
	switch sess.State {
	case stateWeightInput:
		return h.weightInput(c, sess)
	case stateFoodText:
		return h.foodDescribe(c)
	case stateFoodPortionEdit:
		return h.foodPortionInput(c, sess)
	case stateFoodTitle, stateFoodPortion, stateFoodCalories, stateFoodProtein,
		stateFoodCarbs, stateFoodFat:
		return h.foodManualStep(c, sess)
	case stateMeasureChest, stateMeasureWaist, stateMeasureHips,
		stateMeasureBicep, stateMeasureThigh:
		return h.bodyStep(c, sess)
	case stateMedName, stateMedDosage, stateMedUnit, stateMedFrequency, stateMedTimes:
		return h.medAddStep(c, sess)
	}

	// Nothing pending: treat a bare message as a meal description when
	// estimation is available, since that is the most common thing to type.
	if h.Food.EstimationAvailable() {
		return h.foodDescribe(c)
	}
	return c.Send("Use the menu below, or /help for the commands.", mainMenu())
}

// fail logs the underlying error and tells the user something they can act on.
func (h *Handler) fail(c tele.Context, err error, userMessage string) error {
	if errors.Is(err, service.ErrInvalidInput) {
		return c.Send("⚠️ " + trimErr(err))
	}
	h.Log.Error("handler failed",
		"update_id", c.Update().ID,
		"telegram_id", c.Sender().ID,
		"error", err)
	return c.Send(userMessage)
}

// trimErr renders a validation error without the sentinel prefix.
func trimErr(err error) string {
	msg := err.Error()
	for _, prefix := range []string{
		service.ErrInvalidInput.Error() + ": ",
		service.ErrRateLimited.Error() + ": ",
	} {
		if len(msg) > len(prefix) && msg[:len(prefix)] == prefix {
			return msg[len(prefix):]
		}
	}
	return msg
}

// respond acknowledges a callback so the client stops showing a spinner.
func respond(c tele.Context, text string) error {
	if c.Callback() == nil {
		return nil
	}
	return c.Respond(&tele.CallbackResponse{Text: text})
}

const helpText = `Commands

/weight 75.4 — log a weigh-in
/food oatmeal 60 g with a banana — estimate a meal
/fast — start a fast, /stopfast — end it, /status — progress
/today — today's nutrition
/stats — weight, fasting and nutrition over a period
/undo — remove the most recent entry

Settings
/limit 2200 — daily calorie budget (/limit off to clear)
/fastgoal 16 — default fasting target in hours
/tz Europe/Amsterdam — your timezone, which defines when a day starts

You can also just send a photo of a meal, or describe it in a message.`
