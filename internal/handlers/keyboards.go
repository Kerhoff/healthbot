package handlers

import (
	"strconv"

	tele "gopkg.in/telebot.v3"

	"github.com/kerhoff/healthbot/internal/domain"
)

// Reply-keyboard labels. A menu-driven interface keeps the bot usable one
// handed on a phone, which typing commands does not.
const (
	labelWeight     = "⚖️ Weight"
	labelFasting    = "⏱ Fasting"
	labelFood       = "🍽 Food"
	labelMeds       = "💊 Meds"
	labelBody       = "📏 Body"
	labelStats      = "📊 Stats"
	labelBack       = "◀️ Back"
	labelCancel     = "❌ Cancel"
	labelSkip       = "⏭ Skip"
	labelLogWeight  = "➕ Log weight"
	labelWeightHist = "📈 Trend"
	labelFastStart  = "▶️ Start fast"
	labelFastStop   = "⏹ End fast"
	labelFastStatus = "📍 Status"
	labelFoodDesc   = "✍️ Describe a meal"
	labelFoodManual = "🔢 Enter macros"
	labelFoodToday  = "📋 Today"
	labelMedTake    = "✅ Take"
	// Distinct from labelFoodToday: reply-keyboard buttons are routed by their
	// literal text, so two menus sharing a label would collide on one handler.
	labelMedToday  = "📋 Schedule"
	labelMedManage = "⚙️ Manage"
	labelBodyLog   = "➕ Log measurements"
	labelBodyLast  = "📋 Last entry"
)

// Callback uniques. The payload after the unique carries only an id or a short
// key: Telegram caps callback data at 64 bytes, which is exactly why an
// estimate is persisted first and referenced by row id rather than by value.
const (
	cbFoodConfirm = "fd_ok"
	cbFoodLess    = "fd_less"
	cbFoodMore    = "fd_more"
	cbFoodPortion = "fd_portion"
	cbFoodSlot    = "fd_slot"
	cbFoodSetSlot = "fd_setslot"
	cbFoodDelete  = "fd_del"

	cbFastPreset = "fast_preset"
	cbStatsRange = "stats_range"

	cbMedTake    = "med_take"
	cbMedSnooze  = "med_snooze"
	cbMedSkip    = "med_skip"
	cbMedOff     = "med_off"
	cbMedAdd     = "med_add"
	cbMedPending = "med_pending"
)

// endpoint builds the handler endpoint for a callback unique.
func endpoint(unique string) *tele.Btn { return &tele.Btn{Unique: unique} }

func menu(rows ...func(*tele.ReplyMarkup) tele.Row) *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{ResizeKeyboard: true}
	built := make([]tele.Row, 0, len(rows))
	for _, r := range rows {
		built = append(built, r(m))
	}
	m.Reply(built...)
	return m
}

func row(labels ...string) func(*tele.ReplyMarkup) tele.Row {
	return func(m *tele.ReplyMarkup) tele.Row {
		btns := make([]tele.Btn, 0, len(labels))
		for _, l := range labels {
			btns = append(btns, m.Text(l))
		}
		return m.Row(btns...)
	}
}

func mainMenu() *tele.ReplyMarkup {
	return menu(
		row(labelWeight, labelFasting),
		row(labelFood, labelMeds),
		row(labelBody, labelStats),
	)
}

func weightMenu() *tele.ReplyMarkup {
	return menu(row(labelLogWeight, labelWeightHist), row(labelBack))
}

func fastingMenu() *tele.ReplyMarkup {
	return menu(row(labelFastStart, labelFastStop), row(labelFastStatus), row(labelBack))
}

func foodMenu() *tele.ReplyMarkup {
	return menu(row(labelFoodDesc, labelFoodManual), row(labelFoodToday), row(labelBack))
}

func medsMenu() *tele.ReplyMarkup {
	return menu(row(labelMedTake, labelMedToday), row(labelMedManage), row(labelBack))
}

func bodyMenu() *tele.ReplyMarkup {
	return menu(row(labelBodyLog, labelBodyLast), row(labelBack))
}

func cancelMenu() *tele.ReplyMarkup     { return menu(row(labelCancel)) }
func skipCancelMenu() *tele.ReplyMarkup { return menu(row(labelSkip, labelCancel)) }
func unitMenu() *tele.ReplyMarkup       { return menu(row("mg", "ml", "units"), row(labelCancel)) }
func frequencyMenu() *tele.ReplyMarkup  { return menu(row("daily", "weekly"), row(labelCancel)) }

// foodCard is the inline keyboard attached to a pending estimate. The user
// corrects the numbers here, before anything counts towards the day.
func foodCard(id int64) *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	arg := strconv.FormatInt(id, 10)
	m.Inline(
		m.Row(
			m.Data("➖10%", cbFoodLess, arg),
			m.Data("➕10%", cbFoodMore, arg),
			m.Data("⚖️ Portion", cbFoodPortion, arg),
		),
		m.Row(
			m.Data("🕒 Slot", cbFoodSlot, arg),
			m.Data("🗑 Discard", cbFoodDelete, arg),
		),
		m.Row(m.Data("✅ Save", cbFoodConfirm, arg)),
	)
	return m
}

// foodSlotPicker lets the user move an entry to another meal slot.
func foodSlotPicker(id int64) *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	arg := strconv.FormatInt(id, 10)
	slots := []domain.MealType{domain.Breakfast, domain.Lunch, domain.Dinner, domain.Snack}
	btns := make([]tele.Btn, 0, len(slots))
	for _, mt := range slots {
		btns = append(btns, m.Data(string(mt), cbFoodSetSlot, arg, string(mt)))
	}
	m.Inline(m.Row(btns[0], btns[1]), m.Row(btns[2], btns[3]))
	return m
}

func fastPresetPicker() *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	btns := make([]tele.Btn, 0, len(domain.FastPresets))
	for _, p := range domain.FastPresets {
		btns = append(btns, m.Data(p.Label, cbFastPreset, p.Key))
	}
	m.Inline(m.Row(btns...), m.Row(m.Data("No goal", cbFastPreset, "none")))
	return m
}

func statsRangePicker() *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	btns := make([]tele.Btn, 0, 3)
	for _, d := range []int{7, 30, 90} {
		btns = append(btns, m.Data(strconv.Itoa(d)+" days", cbStatsRange, strconv.Itoa(d)))
	}
	m.Inline(m.Row(btns...))
	return m
}

func doseCard(doseID int64) *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	arg := strconv.FormatInt(doseID, 10)
	m.Inline(m.Row(
		m.Data("✅ Taken", cbMedTake, arg),
		m.Data("⏰ +30m", cbMedSnooze, arg),
		m.Data("⏭ Skip", cbMedSkip, arg),
	))
	return m
}

func pendingDoseList(doses []*domain.MedicationLog) *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	rows := make([]tele.Row, 0, len(doses))
	for _, d := range doses {
		label := d.MedName + " " + domain.FormatDose(d.MedDosage, d.MedUnit)
		rows = append(rows, m.Row(m.Data(label, cbMedPending, strconv.FormatInt(d.ID, 10))))
	}
	m.Inline(rows...)
	return m
}

func medManageList(meds []*domain.Medication) *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	rows := make([]tele.Row, 0, len(meds)+1)
	for _, med := range meds {
		rows = append(rows, m.Row(m.Data("🗑 "+med.Name, cbMedOff, strconv.FormatInt(med.ID, 10))))
	}
	rows = append(rows, m.Row(m.Data("➕ Add medication", cbMedAdd, "new")))
	m.Inline(rows...)
	return m
}
