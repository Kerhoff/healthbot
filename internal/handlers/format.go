package handlers

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/service"
)

// parseNumber accepts both decimal separators, since a phone keyboard offers
// whichever the user's locale prefers.
func parseNumber(s string) (float64, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", "."))
	s = strings.TrimSuffix(s, ".")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func signed(v float64, unit string) string {
	if v > 0 {
		return fmt.Sprintf("+%.1f %s", v, unit)
	}
	return fmt.Sprintf("%.1f %s", v, unit)
}

// formatFoodCard renders a pending estimate for review.
func formatFoodCard(f *domain.FoodLog, loc *time.Location) string {
	protein, carbs, fat := f.Macros()
	var b strings.Builder

	fmt.Fprintf(&b, "🍽 %s\n", f.Name())
	fmt.Fprintf(&b, "Portion: %.0f g · %s\n", f.PortionG, f.MealType)
	fmt.Fprintf(&b, "%d kcal · P %.0f g · C %.0f g · F %.0f g\n",
		f.Kcal(), protein, carbs, fat)

	if f.LLMConfidence != nil {
		fmt.Fprintf(&b, "\n%s Model confidence: %s", f.LLMConfidence.Emoji(), *f.LLMConfidence)
		if *f.LLMConfidence == domain.ConfidenceLow {
			b.WriteString("\nWorth correcting the portion before saving.")
		}
	}
	fmt.Fprintf(&b, "\n🕒 %s", f.RecordedAt.In(loc).Format("15:04"))
	return b.String()
}

// formatDay renders the nutrition summary of one local day.
func formatDay(totals domain.DayTotals, entries []*domain.FoodLog, loc *time.Location) string {
	if totals.Entries == 0 {
		return "📋 Nothing logged today yet."
	}

	var b strings.Builder
	b.WriteString("📋 Today\n\n")
	for _, e := range entries {
		fmt.Fprintf(&b, "· %s — %s, %.0f g, %d kcal\n",
			e.RecordedAt.In(loc).Format("15:04"), e.Name(), e.PortionG, e.Kcal())
	}

	fmt.Fprintf(&b, "\n%d kcal · P %.0f g · C %.0f g · F %.0f g",
		totals.Calories, totals.Protein, totals.Carbs, totals.Fat)

	if remaining, ok := totals.Remaining(); ok {
		if remaining >= 0 {
			fmt.Fprintf(&b, "\n🎯 %d kcal left of %d", remaining, *totals.Limit)
		} else {
			fmt.Fprintf(&b, "\n⚠️ %d kcal over the %d limit", -remaining, *totals.Limit)
		}
	}
	return b.String()
}

// formatFastStatus renders an open session, with progress when a goal is set.
func formatFastStatus(f *domain.FastSession, now time.Time, loc *time.Location) string {
	elapsed := f.Elapsed(now)
	var b strings.Builder

	fmt.Fprintf(&b, "⏱ Fasting for %s\nStarted %s",
		domain.FormatDuration(elapsed), f.StartedAt.In(loc).Format("15:04 on 2 Jan"))

	if f.TargetHours != nil {
		target := time.Duration(*f.TargetHours * float64(time.Hour))
		progress := f.Progress(now)
		fmt.Fprintf(&b, "\n\nGoal: %.0fh\n%s %.0f%%", *f.TargetHours, progressBar(progress), progress*100)
		if remaining := target - elapsed; remaining > 0 {
			fmt.Fprintf(&b, "\n%s to go — until %s",
				domain.FormatDuration(remaining), f.StartedAt.Add(target).In(loc).Format("15:04"))
		} else {
			fmt.Fprintf(&b, "\n🎉 Goal reached %s ago", domain.FormatDuration(-remaining))
		}
	}
	return b.String()
}

func progressBar(fraction float64) string {
	const width = 10
	if fraction < 0 {
		fraction = 0
	}
	if fraction > 1 {
		fraction = 1
	}
	filled := int(fraction*width + 0.5)
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

// formatWeightTrend renders the weigh-in series and its moving average.
func formatWeightTrend(t service.WeightTrend) string {
	if t.Count == 0 {
		return "No weigh-ins in this period yet."
	}

	var b strings.Builder
	fmt.Fprintf(&b, "⚖️ Weight — last %d days\n\n", t.Days)
	fmt.Fprintf(&b, "Now: %.1f kg (%s)\n", t.Last, signed(t.Delta(), "kg"))
	fmt.Fprintf(&b, "Range: %.1f–%.1f kg · avg %.1f kg\n", t.Min, t.Max, t.Avg)
	fmt.Fprintf(&b, "%d weigh-ins over %d days\n", t.Count, len(t.Points))

	if len(t.Points) > 0 {
		last := t.Points[len(t.Points)-1]
		fmt.Fprintf(&b, "\n7-day average: %.2f kg", last.MA7)
		if last.SamplesInWindow < 2 {
			b.WriteString(" (only one day in the window)")
		}
	}

	// A short tail is more useful on a phone than the whole series.
	tail := t.Points
	if len(tail) > 10 {
		tail = tail[len(tail)-10:]
	}
	b.WriteString("\n\n")
	for _, p := range tail {
		fmt.Fprintf(&b, "%s  %.1f  (7d %.2f)\n", p.Date.Format("02 Jan"), p.Value, p.MA7)
	}
	return b.String()
}

// formatReport renders the full statistics report.
func formatReport(r *service.Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "📊 Last %d days\n", r.Days)

	if r.Weight.Count > 0 {
		fmt.Fprintf(&b, "\n⚖️ Weight\n%.1f → %.1f kg (%s)\n7-day average now %.2f kg\n",
			r.Weight.First, r.Weight.Last, signed(r.Weight.Delta(), "kg"),
			r.Weight.Points[len(r.Weight.Points)-1].MA7)
	}

	if r.Fasting.Count > 0 {
		fmt.Fprintf(&b, "\n⏱ Fasting\n%d sessions · %.0fh total · %.1fh average · longest %.1fh\n",
			r.Fasting.Count, r.Fasting.TotalHours, r.Fasting.AvgHours, r.Fasting.LongestHrs)
		if r.Fasting.GoalsSet > 0 {
			fmt.Fprintf(&b, "Goals met: %d of %d\n", r.Fasting.GoalsMet, r.Fasting.GoalsSet)
		}
	}

	if r.Nutrition.DaysLogged > 0 {
		n := r.Nutrition
		fmt.Fprintf(&b, "\n🍽 Nutrition (over %d logged days)\n%.0f kcal · P %.0f g · C %.0f g · F %.0f g per day\n",
			n.DaysLogged, n.AvgCalories, n.AvgProtein, n.AvgCarbs, n.AvgFat)
		if n.DaysOver > 0 {
			fmt.Fprintf(&b, "Over budget on %d days\n", n.DaysOver)
		}
	}

	if r.Adherence.Total() > 0 {
		a := r.Adherence
		fmt.Fprintf(&b, "\n💊 Medication\n%.0f%% adherence — %d taken, %d skipped, %d missed\n",
			a.Rate(), a.Taken, a.Skipped, a.Missed)
	}

	if len(r.Deltas) > 0 {
		b.WriteString("\n📏 Measurements\n")
		for _, part := range []string{"chest", "waist", "hips", "bicep", "thigh"} {
			v, ok := r.Deltas[part]
			if !ok {
				continue
			}
			fmt.Fprintf(&b, "%s: %.1f → %.1f cm (%s)\n", part, v[0], v[1], signed(v[1]-v[0], "cm"))
		}
	}

	if b.Len() < 30 {
		return fmt.Sprintf("📊 Last %d days\n\nNothing logged in this period yet.", r.Days)
	}
	return b.String()
}
