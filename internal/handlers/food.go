package handlers

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	tele "gopkg.in/telebot.v3"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/service"
)

func (h *Handler) foodPrompt(c tele.Context) error {
	if !h.Food.EstimationAvailable() {
		return c.Send("Estimation is offline. Use “"+labelFoodManual+"” to enter the numbers yourself.", foodMenu())
	}
	h.Sessions.Set(c.Sender().ID, StateFoodText, nil)
	return c.Send("Describe what you ate, for example “oatmeal 60 g with a banana”:", cancelMenu())
}

// foodCommand handles "/food <description>".
func (h *Handler) foodCommand(c tele.Context) error {
	payload := strings.TrimSpace(c.Message().Payload)
	if payload == "" {
		return h.foodPrompt(c)
	}
	return h.estimateText(c, payload)
}

// foodDescribe handles a free-text description, either prompted or typed
// straight into the chat.
func (h *Handler) foodDescribe(c tele.Context) error {
	return h.estimateText(c, c.Text())
}

func (h *Handler) estimateText(c tele.Context, description string) error {
	u := userFrom(c)
	h.Sessions.Clear(c.Sender().ID)

	if err := c.Notify(tele.Typing); err != nil {
		h.Log.Debug("could not send the typing indicator", "error", err)
	}

	f, err := h.Food.EstimateFromText(reqCtx(c), u, description)
	if err != nil {
		return h.estimationFailed(c, err)
	}
	return c.Send(formatFoodCard(f, u.Loc()), foodCard(f.ID))
}

// onPhoto estimates a meal from a picture.
func (h *Handler) onPhoto(c tele.Context) error {
	u := userFrom(c)
	h.Sessions.Clear(c.Sender().ID)

	photo := c.Message().Photo
	if photo == nil {
		return nil
	}
	if !h.Food.EstimationAvailable() {
		return c.Send("Estimation is offline, so I cannot read the photo. "+
			"Use “"+labelFoodManual+"” to enter the numbers yourself.", foodMenu())
	}
	if err := c.Notify(tele.UploadingPhoto); err != nil {
		h.Log.Debug("could not send the upload indicator", "error", err)
	}

	data, err := h.downloadPhoto(c, &photo.File)
	if err != nil {
		return h.fail(c, err, "Could not download the photo. Please try again.")
	}

	f, err := h.Food.EstimateFromPhoto(reqCtx(c), u, data, c.Message().Caption, photo.FileID)
	if err != nil {
		return h.estimationFailed(c, err)
	}
	return c.Send(formatFoodCard(f, u.Loc()), foodCard(f.ID))
}

// downloadPhoto reads at most MaxPhotoBytes so an oversized upload cannot
// exhaust memory.
func (h *Handler) downloadPhoto(c tele.Context, file *tele.File) ([]byte, error) {
	reader, err := c.Bot().File(file)
	if err != nil {
		return nil, fmt.Errorf("open telegram file: %w", err)
	}
	defer func() { _ = reader.Close() }()

	data, err := io.ReadAll(io.LimitReader(reader, h.MaxPhotoBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read telegram file: %w", err)
	}
	if int64(len(data)) > h.MaxPhotoBytes {
		return nil, fmt.Errorf("photo exceeds %d bytes", h.MaxPhotoBytes)
	}
	return data, nil
}

// estimationFailed degrades gracefully: an unreachable model must not cost the
// user their entry, so manual entry is offered straight away.
func (h *Handler) estimationFailed(c tele.Context, err error) error {
	switch {
	case errors.Is(err, service.ErrInvalidInput):
		return c.Send("⚠️ " + trimErr(err))
	case errors.Is(err, service.ErrRateLimited):
		return c.Send("⏳ "+trimErr(err)+"\nYou can still enter the numbers yourself.", foodMenu())
	case errors.Is(err, service.ErrEstimationUnavailable):
		h.Log.Warn("estimation unavailable", "telegram_id", c.Sender().ID, "error", err)
		return c.Send("I could not reach the estimator. Enter the numbers yourself for now.", foodMenu())
	}
	return h.fail(c, err, "Could not estimate that. Please try again.")
}

// --- inline correction of a pending estimate ---

func callbackID(c tele.Context) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(c.Data()), 10, 64)
}

// refreshCard rewrites the estimate card in place after a correction.
func (h *Handler) refreshCard(c tele.Context, f *domain.FoodLog) error {
	return c.Edit(formatFoodCard(f, userFrom(c).Loc()), foodCard(f.ID))
}

func (h *Handler) foodScaleDown(c tele.Context) error { return h.foodScale(c, 0.9) }
func (h *Handler) foodScaleUp(c tele.Context) error   { return h.foodScale(c, 1.1) }

func (h *Handler) foodScale(c tele.Context, factor float64) error {
	if err := respond(c, ""); err != nil {
		return err
	}
	id, err := callbackID(c)
	if err != nil {
		return c.Send("That entry is gone.")
	}

	f, err := h.Food.ScalePortion(reqCtx(c), userFrom(c), id, factor)
	if errors.Is(err, service.ErrNotFound) {
		return c.Send("That entry is gone.")
	}
	if err != nil {
		return h.fail(c, err, "Could not adjust the portion.")
	}
	return h.refreshCard(c, f)
}

func (h *Handler) foodPortionPrompt(c tele.Context) error {
	if err := respond(c, ""); err != nil {
		return err
	}
	id, err := callbackID(c)
	if err != nil {
		return c.Send("That entry is gone.")
	}
	h.Sessions.Set(c.Sender().ID, StateFoodPortionEdit, map[string]string{
		"food_id": strconv.FormatInt(id, 10),
	})
	return c.Send("Enter the portion in grams:", cancelMenu())
}

func (h *Handler) foodPortionInput(c tele.Context, sess Session) error {
	grams, ok := parseNumber(c.Text())
	if !ok {
		return c.Send("⚠️ That is not a number. Enter the portion in grams:", cancelMenu())
	}
	u := userFrom(c)

	f, err := h.Food.AdjustPortion(reqCtx(c), u, sess.ID("food_id"), grams)
	if errors.Is(err, service.ErrNotFound) {
		h.Sessions.Clear(c.Sender().ID)
		return c.Send("That entry is gone.", foodMenu())
	}
	if err != nil {
		return h.fail(c, err, "Could not adjust the portion.")
	}
	h.Sessions.Clear(c.Sender().ID)
	return c.Send(formatFoodCard(f, u.Loc()), foodCard(f.ID))
}

func (h *Handler) foodSlotPrompt(c tele.Context) error {
	if err := respond(c, ""); err != nil {
		return err
	}
	id, err := callbackID(c)
	if err != nil {
		return c.Send("That entry is gone.")
	}
	return c.Edit("Which meal is this?", foodSlotPicker(id))
}

// foodSetSlot handles the "<id>|<meal type>" payload of the slot picker.
func (h *Handler) foodSetSlot(c tele.Context) error {
	if err := respond(c, ""); err != nil {
		return err
	}
	parts := strings.Split(c.Data(), "|")
	if len(parts) != 2 {
		return c.Send("That entry is gone.")
	}
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return c.Send("That entry is gone.")
	}

	f, err := h.Food.SetMealType(reqCtx(c), userFrom(c), id, domain.MealType(parts[1]))
	if errors.Is(err, service.ErrNotFound) {
		return c.Send("That entry is gone.")
	}
	if err != nil {
		return h.fail(c, err, "Could not change the meal.")
	}
	return h.refreshCard(c, f)
}

func (h *Handler) foodConfirm(c tele.Context) error {
	if err := respond(c, "Saved"); err != nil {
		return err
	}
	id, err := callbackID(c)
	if err != nil {
		return c.Send("That entry is gone.")
	}
	u := userFrom(c)

	f, err := h.Food.Confirm(reqCtx(c), u, id)
	if errors.Is(err, service.ErrNotFound) {
		return c.Send("That entry is gone.")
	}
	if err != nil {
		return h.fail(c, err, "Could not save the entry.")
	}

	msg := fmt.Sprintf("✅ Saved: %s — %.0f g, %d kcal", f.Name(), f.PortionG, f.Kcal())
	if totals, _, err := h.Food.Today(reqCtx(c), u); err == nil {
		msg += fmt.Sprintf("\nToday: %d kcal", totals.Calories)
		if remaining, ok := totals.Remaining(); ok {
			if remaining >= 0 {
				msg += fmt.Sprintf(" · %d left", remaining)
			} else {
				msg += fmt.Sprintf(" · %d over", -remaining)
			}
		}
	}
	// Drop the buttons: the entry is no longer editable through this card.
	return c.Edit(msg)
}

func (h *Handler) foodDiscard(c tele.Context) error {
	if err := respond(c, "Discarded"); err != nil {
		return err
	}
	id, err := callbackID(c)
	if err != nil {
		return c.Send("That entry is gone.")
	}
	if err := h.Food.Discard(reqCtx(c), userFrom(c), id); err != nil &&
		!errors.Is(err, service.ErrNotFound) {
		return h.fail(c, err, "Could not discard the entry.")
	}
	return c.Edit("🗑 Discarded.")
}

func (h *Handler) foodToday(c tele.Context) error {
	u := userFrom(c)
	totals, entries, err := h.Food.Today(reqCtx(c), u)
	if err != nil {
		return h.fail(c, err, "Could not load today's entries.")
	}
	return c.Send(formatDay(totals, entries, u.Loc()), foodMenu())
}

// --- manual entry wizard ---

func (h *Handler) foodManualStart(c tele.Context) error {
	h.Sessions.Set(c.Sender().ID, StateFoodTitle, nil)
	return c.Send("What did you eat?", cancelMenu())
}

// foodManualStep walks the wizard. Each step keeps the session on a bad value
// so the user can retype instead of starting over.
func (h *Handler) foodManualStep(c tele.Context, sess Session) error {
	userID := c.Sender().ID
	data := sess.Data
	input := strings.TrimSpace(c.Text())

	switch sess.State {
	case StateFoodTitle:
		if input == "" {
			return c.Send("⚠️ Give it a name:", cancelMenu())
		}
		data["title"] = input
		h.Sessions.Set(userID, StateFoodPortion, data)
		return c.Send("Portion in grams:", cancelMenu())

	case StateFoodPortion:
		if _, ok := parseNumber(input); !ok {
			return c.Send("⚠️ Enter the portion in grams, for example 250:", cancelMenu())
		}
		data["portion"] = input
		h.Sessions.Set(userID, StateFoodCalories, data)
		return c.Send("Calories (kcal):", cancelMenu())

	case StateFoodCalories:
		if _, ok := parseNumber(input); !ok {
			return c.Send("⚠️ Enter the calories, for example 480:", cancelMenu())
		}
		data["calories"] = input
		h.Sessions.Set(userID, StateFoodProtein, data)
		return c.Send("Protein in grams (or “"+labelSkip+"”):", skipCancelMenu())

	case StateFoodProtein:
		if !storeOptionalMacro(data, "protein", input) {
			return c.Send("⚠️ Enter the protein in grams, or skip:", skipCancelMenu())
		}
		h.Sessions.Set(userID, StateFoodCarbs, data)
		return c.Send("Carbs in grams (or “"+labelSkip+"”):", skipCancelMenu())

	case StateFoodCarbs:
		if !storeOptionalMacro(data, "carbs", input) {
			return c.Send("⚠️ Enter the carbs in grams, or skip:", skipCancelMenu())
		}
		h.Sessions.Set(userID, StateFoodFat, data)
		return c.Send("Fat in grams (or “"+labelSkip+"”):", skipCancelMenu())

	case StateFoodFat:
		if !storeOptionalMacro(data, "fat", input) {
			return c.Send("⚠️ Enter the fat in grams, or skip:", skipCancelMenu())
		}
		return h.saveManual(c, Session{State: sess.State, Data: data})
	}
	return nil
}

func storeOptionalMacro(data map[string]string, key, input string) bool {
	if strings.EqualFold(input, labelSkip) || strings.EqualFold(input, "skip") || input == "-" {
		data[key] = "0"
		return true
	}
	if _, ok := parseNumber(input); !ok {
		return false
	}
	data[key] = input
	return true
}

func (h *Handler) saveManual(c tele.Context, sess Session) error {
	u := userFrom(c)

	f, err := h.Food.LogManual(reqCtx(c), u, service.ManualEntry{
		Title:    sess.Data["title"],
		PortionG: sess.Num("portion"),
		Calories: int(sess.Num("calories")),
		ProteinG: sess.Num("protein"),
		CarbsG:   sess.Num("carbs"),
		FatG:     sess.Num("fat"),
	})
	if err != nil {
		return h.fail(c, err, "Could not save the entry. Please try again.")
	}
	h.Sessions.Clear(c.Sender().ID)

	protein, carbs, fat := f.Macros()
	msg := fmt.Sprintf("✅ Saved: %s — %.0f g, %d kcal · P %.0f g · C %.0f g · F %.0f g",
		f.Name(), f.PortionG, f.Kcal(), protein, carbs, fat)
	if totals, _, err := h.Food.Today(reqCtx(c), u); err == nil {
		msg += fmt.Sprintf("\nToday: %d kcal", totals.Calories)
	}
	return c.Send(msg, foodMenu())
}
