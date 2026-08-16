// Package domain holds the types shared by the storage, service and handler
// layers. It depends on nothing but the standard library, which is what keeps
// the repository interfaces declarable in their consumers.
package domain

import (
	"fmt"
	"time"
)

// FastStatus is the lifecycle of a fasting session. It is mirrored by a CHECK
// constraint in migration 003; adding a value here means adding it there too.
type FastStatus string

// The fasting lifecycle values recognised by the schema.
const (
	FastActive    FastStatus = "active"
	FastCompleted FastStatus = "completed"
	// FastAbandoned marks a session the user never closed. The scheduler sets
	// it, and statistics exclude it.
	FastAbandoned FastStatus = "abandoned"
)

// FoodSource records where a food entry's numbers came from. It is orthogonal
// to LLMConfidence: a vision estimate can be low confidence, a text estimate
// can be high, and a manual entry has no confidence at all.
type FoodSource string

// The recognised origins of a food entry's numbers.
const (
	SourceLLMText   FoodSource = "llm_text"
	SourceLLMVision FoodSource = "llm_vision"
	SourceManual    FoodSource = "manual"
)

// Confidence is how much the model trusts its own estimate.
type Confidence string

// The confidence levels the model may report.
const (
	ConfidenceLow    Confidence = "low"
	ConfidenceMedium Confidence = "medium"
	ConfidenceHigh   Confidence = "high"
)

// Valid reports whether the confidence is one the schema accepts.
func (c Confidence) Valid() bool {
	switch c {
	case ConfidenceLow, ConfidenceMedium, ConfidenceHigh:
		return true
	}
	return false
}

// Emoji renders a confidence as a single glyph for chat output.
func (c Confidence) Emoji() string {
	switch c {
	case ConfidenceHigh:
		return "🟢"
	case ConfidenceMedium:
		return "🟡"
	case ConfidenceLow:
		return "🔴"
	}
	return "⚪️"
}

// MealType is the slot a food entry belongs to.
type MealType string

// The meal slots an entry can belong to.
const (
	Breakfast MealType = "breakfast"
	Lunch     MealType = "lunch"
	Dinner    MealType = "dinner"
	Snack     MealType = "snack"
)

// Valid reports whether the meal type is one the schema accepts.
func (m MealType) Valid() bool {
	switch m {
	case Breakfast, Lunch, Dinner, Snack:
		return true
	}
	return false
}

// MealTypeForHour picks a sensible default slot so the user is not asked for it
// on every entry.
func MealTypeForHour(hour int) MealType {
	switch {
	// Before dawn is a late-night snack, not breakfast.
	case hour < 5:
		return Snack
	case hour < 11:
		return Breakfast
	case hour < 16:
		return Lunch
	case hour < 22:
		return Dinner
	default:
		return Snack
	}
}

// User is a bot user. Location is resolved from Timezone at load time so that
// every caller computing a local date uses the same, already-validated zone.
type User struct {
	ID                int64
	TelegramID        int64
	Timezone          string
	Location          *time.Location
	DailyCalorieLimit *int
	DefaultFastHours  *float64
	CreatedAt         time.Time
}

// Loc returns the user's timezone, falling back to UTC rather than panicking on
// a zone the host has no data for.
func (u *User) Loc() *time.Location {
	if u == nil || u.Location == nil {
		return time.UTC
	}
	return u.Location
}

// LocalDate converts an instant to the calendar day it falls on for this user.
// Every daily aggregate in the system is keyed by the result of this function,
// which is why it is computed here in Go: the SQL equivalent depends on the
// timezone database and is only STABLE, so it cannot back a generated column.
func (u *User) LocalDate(t time.Time) time.Time {
	local := t.In(u.Loc())
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

// Today is the user's current calendar day.
func (u *User) Today(now time.Time) time.Time { return u.LocalDate(now) }

// WeightLog is a single weigh-in.
type WeightLog struct {
	ID         int64
	UserID     int64
	RecordedAt time.Time
	LocalDate  time.Time
	WeightKg   float64
	Note       *string
}

// FastSession is one fasting window.
type FastSession struct {
	ID          int64
	UserID      int64
	StartedAt   time.Time
	EndedAt     *time.Time
	Status      FastStatus
	TargetHours *float64
	LocalDate   time.Time
	Notes       *string
}

// Elapsed is how long the session has run, up to now for an open one.
func (f *FastSession) Elapsed(now time.Time) time.Duration {
	if f.EndedAt != nil {
		return f.EndedAt.Sub(f.StartedAt)
	}
	return now.Sub(f.StartedAt)
}

// Progress is the fraction of the target reached, or 0 if no target was set.
func (f *FastSession) Progress(now time.Time) float64 {
	if f.TargetHours == nil || *f.TargetHours <= 0 {
		return 0
	}
	return f.Elapsed(now).Hours() / *f.TargetHours
}

// FoodLog is one eaten item. Macros are stored for PortionG grams, never as an
// opaque total, so a corrected portion can rescale them.
type FoodLog struct {
	ID            int64
	UserID        int64
	RecordedAt    time.Time
	LocalDate     time.Time
	MealType      MealType
	Title         *string
	PortionG      float64
	Calories      *int
	ProteinG      *float64
	CarbsG        *float64
	FatG          *float64
	Source        FoodSource
	LLMConfidence *Confidence
	LLMRaw        []byte
	PhotoFileID   *string
	Confirmed     bool
}

// Kcal is the entry's calorie count, or zero when the model returned none.
func (f *FoodLog) Kcal() int {
	if f.Calories == nil {
		return 0
	}
	return *f.Calories
}

// Macros returns protein, carbs and fat with nils flattened to zero.
func (f *FoodLog) Macros() (protein, carbs, fat float64) {
	if f.ProteinG != nil {
		protein = *f.ProteinG
	}
	if f.CarbsG != nil {
		carbs = *f.CarbsG
	}
	if f.FatG != nil {
		fat = *f.FatG
	}
	return
}

// Name is a display label for the entry.
func (f *FoodLog) Name() string {
	if f.Title != nil && *f.Title != "" {
		return *f.Title
	}
	return string(f.MealType)
}

// Rescale returns the macros this entry would have at a different portion size.
func (f *FoodLog) Rescale(portionG float64) (calories int, protein, carbs, fat float64) {
	if f.PortionG <= 0 || portionG <= 0 {
		return f.Kcal(), 0, 0, 0
	}
	k := portionG / f.PortionG
	p, c, ft := f.Macros()
	return int(float64(f.Kcal())*k + 0.5), p * k, c * k, ft * k
}

// Estimate is one macro estimate for a portion of food, as produced by the
// model. It lives here rather than in the llm package so that the interface
// consuming it can be declared by the service layer without importing llm.
type Estimate struct {
	Title      string
	PortionG   float64
	Calories   int
	ProteinG   float64
	CarbsG     float64
	FatG       float64
	Confidence Confidence
	// Raw is the verbatim model response, kept for prompt debugging.
	Raw []byte
}

// DayTotals is the running nutrition total for one local day.
type DayTotals struct {
	Date     time.Time
	Entries  int
	Calories int
	Protein  float64
	Carbs    float64
	Fat      float64
	Limit    *int
}

// Remaining is how much of the daily calorie budget is left. The second result
// is false when the user has set no limit.
func (d DayTotals) Remaining() (int, bool) {
	if d.Limit == nil {
		return 0, false
	}
	return *d.Limit - d.Calories, true
}

// Medication is a recurring prescription.
type Medication struct {
	ID        int64
	UserID    int64
	Name      string
	Dosage    float64
	Unit      string
	Frequency string
	Times     []string
	Active    bool
	CreatedAt time.Time
}

// MedicationLog is one scheduled dose and what became of it.
type MedicationLog struct {
	ID           int64
	UserID       int64
	MedicationID int64
	ScheduledAt  time.Time
	LocalDate    time.Time
	TakenAt      *time.Time
	SnoozedUntil *time.Time
	Skipped      bool

	MedName   string
	MedDosage float64
	MedUnit   string
}

// Label renders the dose for a button or list line.
func (m *MedicationLog) Label(loc *time.Location) string {
	return fmt.Sprintf("%s %s @ %s", m.MedName, FormatDose(m.MedDosage, m.MedUnit),
		m.ScheduledAt.In(loc).Format("15:04"))
}

// FormatDose prints a dose without a trailing ".0" on whole numbers.
func FormatDose(dosage float64, unit string) string {
	if dosage == float64(int64(dosage)) {
		return fmt.Sprintf("%d%s", int64(dosage), unit)
	}
	return fmt.Sprintf("%.1f%s", dosage, unit)
}

// BodyMeasurement is one set of tape measurements.
type BodyMeasurement struct {
	ID         int64
	UserID     int64
	RecordedAt time.Time
	LocalDate  time.Time
	HeightCm   *float64
	ChestCm    *float64
	WaistCm    *float64
	HipsCm     *float64
	BicepCm    *float64
	ThighCm    *float64
}

// Parts lists the populated measurements in a stable display order.
func (b *BodyMeasurement) Parts() []struct {
	Name  string
	Value float64
} {
	out := make([]struct {
		Name  string
		Value float64
	}, 0, 5)
	add := func(name string, v *float64) {
		if v != nil {
			out = append(out, struct {
				Name  string
				Value float64
			}{name, *v})
		}
	}
	add("chest", b.ChestCm)
	add("waist", b.WaistCm)
	add("hips", b.HipsCm)
	add("bicep", b.BicepCm)
	add("thigh", b.ThighCm)
	return out
}

// FastPreset is a named fasting protocol.
type FastPreset struct {
	Key   string
	Label string
	Hours float64
}

// FastPresets are the protocols offered in the fasting menu.
var FastPresets = []FastPreset{
	{Key: "16_8", Label: "16:8", Hours: 16},
	{Key: "18_6", Label: "18:6", Hours: 18},
	{Key: "omad", Label: "OMAD (23:1)", Hours: 23},
}

// PresetByKey looks up a preset by its callback key.
func PresetByKey(key string) (FastPreset, bool) {
	for _, p := range FastPresets {
		if p.Key == key {
			return p, true
		}
	}
	return FastPreset{}, false
}

// FormatDuration renders a duration as "16h 20m", dropping the hours when zero.
func FormatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h == 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh %dm", h, m)
}

// Snapshot is a user's current state, sampled for metrics export. Gauges are
// used throughout rather than counters: the exporter samples state on a timer,
// so a counter would reset on every restart and break rate() queries.
type Snapshot struct {
	WeightKg      *float64
	WeightMA7Kg   *float64
	CaloriesToday int
	ProteinToday  float64
	CarbsToday    float64
	FatToday      float64
	CalorieLimit  *int
	FastActive    bool
	FastHours     float64
	AdherenceRate float64
	Measurements  map[string]float64
}
