//go:build integration

package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kerhoff/healthbot/internal/domain"
	"github.com/kerhoff/healthbot/internal/storage"
)

// Every test in this file follows the same shape:
//
//  1. the operation is rejected by the running schema;
//  2. with the constraint dropped inside a rolled-back transaction, the very
//     same operation succeeds.
//
// Step 2 is what makes step 1 meaningful. Without it a passing test proves
// nothing about where the rule lives — it could just as easily be enforced by
// an incidental application check. DDL is transactional in PostgreSQL, so the
// schema is restored whatever the outcome.
func withoutConstraint(t *testing.T, ddl string, fn func(q storage.Querier)) {
	t.Helper()
	ctx := context.Background()

	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, ddl); err != nil {
		t.Fatalf("could not drop the constraint under test (%s): %v", ddl, err)
	}
	fn(tx)
}

func mustUser(t *testing.T, q storage.Querier, telegramID int64) *domain.User {
	t.Helper()
	u, err := storage.NewUserRepo(q).EnsureUser(context.Background(), telegramID, "Europe/Amsterdam")
	if err != nil {
		t.Fatalf("EnsureUser: %v", err)
	}
	return u
}

func session(userID int64, start time.Time, end *time.Time, status domain.FastStatus) *domain.FastSession {
	return &domain.FastSession{
		UserID:    userID,
		StartedAt: start,
		EndedAt:   end,
		Status:    status,
		LocalDate: time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC),
	}
}

// TestOnlyOneActiveFastPerUser covers the partial unique index
// uq_fasting_logs_one_active. This is the invariant the old check-then-insert
// could not uphold: two taps in the same second both passed the SELECT.
func TestOnlyOneActiveFastPerUser(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)
	start := time.Now().Add(-4 * time.Hour)

	repo := storage.NewFastingRepo(testPool)
	if _, err := repo.Start(ctx, session(u.ID, start, nil, domain.FastActive)); err != nil {
		t.Fatalf("first Start: %v", err)
	}

	t.Run("the database rejects a second open session", func(t *testing.T) {
		_, err := repo.Start(ctx, session(u.ID, start.Add(time.Hour), nil, domain.FastActive))
		if !errors.Is(err, storage.ErrActiveFastExists) && !errors.Is(err, storage.ErrOverlappingFast) {
			t.Fatalf("second Start error = %v, want an invariant violation", err)
		}
	})

	t.Run("and it is the constraints doing the work", func(t *testing.T) {
		// Both guards have to go: the exclusion constraint independently
		// forbids two open sessions, since both run to 'infinity'.
		withoutConstraint(t, `
			DROP INDEX uq_fasting_logs_one_active;
			ALTER TABLE fasting_logs DROP CONSTRAINT fasting_logs_no_overlap;`,
			func(q storage.Querier) {
				_, err := storage.NewFastingRepo(q).
					Start(ctx, session(u.ID, start.Add(time.Hour), nil, domain.FastActive))
				if err != nil {
					t.Fatalf("without the constraints the insert should succeed, got: %v", err)
				}
			})
	})

	t.Run("a different user is unaffected", func(t *testing.T) {
		other := mustUser(t, testPool, 2)
		if _, err := repo.Start(ctx, session(other.ID, start, nil, domain.FastActive)); err != nil {
			t.Errorf("another user's session was rejected: %v", err)
		}
	})
}

// TestFastingSessionsMayNotOverlap covers the exclusion constraint
// fasting_logs_no_overlap, which also guards historical sessions.
func TestFastingSessionsMayNotOverlap(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)

	base := time.Date(2026, 6, 10, 8, 0, 0, 0, time.UTC)
	closed := base.Add(16 * time.Hour)
	repo := storage.NewFastingRepo(testPool)

	if _, err := repo.Start(ctx, session(u.ID, base, &closed, domain.FastCompleted)); err != nil {
		t.Fatalf("first session: %v", err)
	}

	overlapStart := base.Add(8 * time.Hour) // inside the first window
	overlapEnd := base.Add(20 * time.Hour)

	t.Run("the database rejects an overlapping session", func(t *testing.T) {
		_, err := repo.Start(ctx, session(u.ID, overlapStart, &overlapEnd, domain.FastCompleted))
		if !errors.Is(err, storage.ErrOverlappingFast) {
			t.Fatalf("error = %v, want ErrOverlappingFast", err)
		}
	})

	t.Run("and it is the constraint doing the work", func(t *testing.T) {
		withoutConstraint(t, `ALTER TABLE fasting_logs DROP CONSTRAINT fasting_logs_no_overlap;`,
			func(q storage.Querier) {
				_, err := storage.NewFastingRepo(q).
					Start(ctx, session(u.ID, overlapStart, &overlapEnd, domain.FastCompleted))
				if err != nil {
					t.Fatalf("without the constraint the insert should succeed, got: %v", err)
				}
			})
	})

	t.Run("an adjacent session is allowed", func(t *testing.T) {
		// tstzrange is half-open, so starting exactly where the last one ended
		// is not an overlap.
		next := closed.Add(4 * time.Hour)
		if _, err := repo.Start(ctx, session(u.ID, closed, &next, domain.FastCompleted)); err != nil {
			t.Errorf("an adjacent session was rejected: %v", err)
		}
	})
}

// TestFastMustEndAfterItStarts covers fasting_logs_end_after_start.
func TestFastMustEndAfterItStarts(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)

	start := time.Date(2026, 6, 10, 20, 0, 0, 0, time.UTC)
	before := start.Add(-time.Hour)

	insert := func(q storage.Querier) error {
		_, err := q.Exec(ctx, `
			INSERT INTO fasting_logs (user_id, started_at, ended_at, status, local_date)
			VALUES ($1, $2, $3, 'completed', $2::date)`, u.ID, start, before)
		return err
	}

	t.Run("the database rejects it", func(t *testing.T) {
		if err := insert(testPool); err == nil {
			t.Fatal("a session ending before it started was accepted")
		}
	})

	t.Run("and it is the constraint doing the work", func(t *testing.T) {
		withoutConstraint(t, `ALTER TABLE fasting_logs DROP CONSTRAINT fasting_logs_end_after_start;`,
			func(q storage.Querier) {
				if err := insert(q); err != nil {
					t.Fatalf("without the constraint the insert should succeed, got: %v", err)
				}
			})
	})
}

// TestOpenSessionIsExactlyAnActiveOne covers fasting_logs_open_iff_active,
// which keeps the status column and ended_at from drifting apart.
func TestOpenSessionIsExactlyAnActiveOne(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)
	start := time.Date(2026, 6, 10, 20, 0, 0, 0, time.UTC)

	// 'completed' with no end time is incoherent.
	insert := func(q storage.Querier) error {
		_, err := q.Exec(ctx, `
			INSERT INTO fasting_logs (user_id, started_at, ended_at, status, local_date)
			VALUES ($1, $2, NULL, 'completed', $2::date)`, u.ID, start)
		return err
	}

	t.Run("the database rejects it", func(t *testing.T) {
		if err := insert(testPool); err == nil {
			t.Fatal("a completed session without an end time was accepted")
		}
	})

	t.Run("and it is the constraint doing the work", func(t *testing.T) {
		withoutConstraint(t, `ALTER TABLE fasting_logs DROP CONSTRAINT fasting_logs_open_iff_active;`,
			func(q storage.Querier) {
				if err := insert(q); err != nil {
					t.Fatalf("without the constraint the insert should succeed, got: %v", err)
				}
			})
	})
}

// TestWeightSanityRange covers weight_logs_kg_sane.
func TestWeightSanityRange(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)
	now := time.Now()

	log := func(kg float64) *domain.WeightLog {
		return &domain.WeightLog{
			UserID: u.ID, RecordedAt: now, LocalDate: u.LocalDate(now), WeightKg: kg,
		}
	}

	t.Run("the database rejects implausible weights", func(t *testing.T) {
		repo := storage.NewWeightRepo(testPool)
		for _, kg := range []float64{7.5, 19.9, 400.1, 1000} {
			if _, err := repo.Insert(ctx, log(kg)); !errors.Is(err, storage.ErrOutOfRange) {
				t.Errorf("Insert(%v) error = %v, want ErrOutOfRange", kg, err)
			}
		}
	})

	t.Run("and it is the constraint doing the work", func(t *testing.T) {
		withoutConstraint(t, `ALTER TABLE weight_logs DROP CONSTRAINT weight_logs_kg_sane;`,
			func(q storage.Querier) {
				if _, err := storage.NewWeightRepo(q).Insert(ctx, log(7.5)); err != nil {
					t.Fatalf("without the constraint the insert should succeed, got: %v", err)
				}
			})
	})

	t.Run("plausible weights are accepted", func(t *testing.T) {
		if _, err := storage.NewWeightRepo(testPool).Insert(ctx, log(82.4)); err != nil {
			t.Errorf("a plausible weight was rejected: %v", err)
		}
	})
}

// TestPortionMustBePositive covers meal_logs_portion_positive. Macros are
// stored per portion, so a zero portion would make every rescale meaningless.
func TestPortionMustBePositive(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)
	now := time.Now()

	entry := func(portion float64) *domain.FoodLog {
		return &domain.FoodLog{
			UserID: u.ID, RecordedAt: now, LocalDate: u.LocalDate(now),
			MealType: domain.Lunch, PortionG: portion,
			Calories: ptrInt(300), Source: domain.SourceManual, Confirmed: true,
		}
	}

	t.Run("the database rejects a non-positive portion", func(t *testing.T) {
		if _, err := storage.NewFoodRepo(testPool).Insert(ctx, entry(0)); !errors.Is(err, storage.ErrOutOfRange) {
			t.Fatalf("error = %v, want ErrOutOfRange", err)
		}
	})

	t.Run("and it is the constraint doing the work", func(t *testing.T) {
		withoutConstraint(t, `ALTER TABLE meal_logs DROP CONSTRAINT meal_logs_portion_positive;`,
			func(q storage.Querier) {
				if _, err := storage.NewFoodRepo(q).Insert(ctx, entry(0)); err != nil {
					t.Fatalf("without the constraint the insert should succeed, got: %v", err)
				}
			})
	})
}

// TestManualEntriesCarryNoConfidence covers
// meal_logs_confidence_requires_llm, the constraint that keeps the two
// orthogonal fields coherent: a hand-typed entry has no model opinion.
func TestManualEntriesCarryNoConfidence(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)
	now := time.Now()

	confidence := domain.ConfidenceHigh
	entry := &domain.FoodLog{
		UserID: u.ID, RecordedAt: now, LocalDate: u.LocalDate(now),
		MealType: domain.Lunch, PortionG: 200, Calories: ptrInt(300),
		Source: domain.SourceManual, LLMConfidence: &confidence, Confirmed: true,
	}

	t.Run("the database rejects the combination", func(t *testing.T) {
		if _, err := storage.NewFoodRepo(testPool).Insert(ctx, entry); !errors.Is(err, storage.ErrOutOfRange) {
			t.Fatalf("error = %v, want ErrOutOfRange", err)
		}
	})

	t.Run("and it is the constraint doing the work", func(t *testing.T) {
		withoutConstraint(t, `ALTER TABLE meal_logs DROP CONSTRAINT meal_logs_confidence_requires_llm;`,
			func(q storage.Querier) {
				if _, err := storage.NewFoodRepo(q).Insert(ctx, entry); err != nil {
					t.Fatalf("without the constraint the insert should succeed, got: %v", err)
				}
			})
	})

	t.Run("an LLM entry with confidence is accepted", func(t *testing.T) {
		llmEntry := *entry
		llmEntry.Source = domain.SourceLLMVision
		if _, err := storage.NewFoodRepo(testPool).Insert(ctx, &llmEntry); err != nil {
			t.Errorf("a vision entry with confidence was rejected: %v", err)
		}
	})
}

// TestFoodSourceIsConstrained covers meal_logs_source_valid.
func TestFoodSourceIsConstrained(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)
	now := time.Now()

	insert := func(q storage.Querier) error {
		_, err := q.Exec(ctx, `
			INSERT INTO meal_logs (user_id, recorded_at, local_date, meal_type, portion_g, source, confirmed)
			VALUES ($1, $2, $3, 'lunch', 100, 'telepathy', TRUE)`, u.ID, now, u.LocalDate(now))
		return err
	}

	t.Run("the database rejects an unknown source", func(t *testing.T) {
		if err := insert(testPool); err == nil {
			t.Fatal("an unknown source was accepted")
		}
	})

	t.Run("and it is the constraint doing the work", func(t *testing.T) {
		withoutConstraint(t, `ALTER TABLE meal_logs DROP CONSTRAINT meal_logs_source_valid;`,
			func(q storage.Querier) {
				if err := insert(q); err != nil {
					t.Fatalf("without the constraint the insert should succeed, got: %v", err)
				}
			})
	})
}

// TestOneDosePerScheduledSlot covers uq_medication_logs_slot, which replaced
// the old "any row within one minute" heuristic that a snooze could defeat.
func TestOneDosePerScheduledSlot(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)

	repo := storage.NewMedicationRepo(testPool)
	med, err := repo.Insert(ctx, &domain.Medication{
		UserID: u.ID, Name: "Metformin", Dosage: 500, Unit: "mg",
		Frequency: "daily", Times: []string{"08:00"},
	})
	if err != nil {
		t.Fatalf("Insert medication: %v", err)
	}

	slot := time.Date(2026, 6, 15, 6, 0, 0, 0, time.UTC)
	if _, err := repo.InsertDose(ctx, u.ID, med.ID, slot, u.LocalDate(slot)); err != nil {
		t.Fatalf("first dose: %v", err)
	}

	t.Run("the database rejects a duplicate slot", func(t *testing.T) {
		_, err := repo.InsertDose(ctx, u.ID, med.ID, slot, u.LocalDate(slot))
		if !errors.Is(err, storage.ErrDuplicateDoseSlot) {
			t.Fatalf("error = %v, want ErrDuplicateDoseSlot", err)
		}
	})

	t.Run("and it is the index doing the work", func(t *testing.T) {
		withoutConstraint(t, `DROP INDEX uq_medication_logs_slot;`, func(q storage.Querier) {
			if _, err := storage.NewMedicationRepo(q).
				InsertDose(ctx, u.ID, med.ID, slot, u.LocalDate(slot)); err != nil {
				t.Fatalf("without the index the insert should succeed, got: %v", err)
			}
		})
	})

	t.Run("snoozing does not free the slot", func(t *testing.T) {
		doses, err := repo.ListDay(ctx, u.ID, u.LocalDate(slot))
		if err != nil || len(doses) == 0 {
			t.Fatalf("ListDay = %v, %v", doses, err)
		}
		if err := repo.Snooze(ctx, doses[0].ID, u.ID, slot.Add(30*time.Minute)); err != nil {
			t.Fatalf("Snooze: %v", err)
		}

		// The schedule must be untouched, so the slot is still occupied.
		after, err := repo.DoseByID(ctx, doses[0].ID, u.ID)
		if err != nil {
			t.Fatalf("DoseByID: %v", err)
		}
		if !after.ScheduledAt.Equal(slot) {
			t.Errorf("ScheduledAt = %v, want the original %v", after.ScheduledAt, slot)
		}
		if _, err := repo.InsertDose(ctx, u.ID, med.ID, slot, u.LocalDate(slot)); !errors.Is(err, storage.ErrDuplicateDoseSlot) {
			t.Errorf("a snoozed slot accepted a duplicate: %v", err)
		}
	})
}

// TestSoftDeleteFreesTheActiveFastSlot checks that the partial predicates and
// soft delete work together: a removed session must stop blocking a new one.
func TestSoftDeleteFreesTheActiveFastSlot(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)
	repo := storage.NewFastingRepo(testPool)

	start := time.Now().Add(-2 * time.Hour)
	first, err := repo.Start(ctx, session(u.ID, start, nil, domain.FastActive))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	if _, err := repo.Start(ctx, session(u.ID, start.Add(time.Minute), nil, domain.FastActive)); err == nil {
		t.Fatal("a second open session was accepted while the first was live")
	}

	if err := repo.SoftDelete(ctx, first.ID, u.ID); err != nil {
		t.Fatalf("SoftDelete: %v", err)
	}
	if _, err := repo.Active(ctx, u.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("Active after a soft delete = %v, want ErrNotFound", err)
	}
	if _, err := repo.Start(ctx, session(u.ID, start.Add(time.Minute), nil, domain.FastActive)); err != nil {
		t.Errorf("a new session after a soft delete was rejected: %v", err)
	}

	// The row is still on disk: soft delete must not destroy history.
	var count int
	if err := testPool.QueryRow(ctx,
		`SELECT COUNT(*) FROM fasting_logs WHERE id = $1 AND deleted_at IS NOT NULL`,
		first.ID).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Errorf("the soft-deleted row is gone; deletion must be logical, not physical")
	}
}

// TestSoftDeletedFoodLeavesTotals checks the WHERE deleted_at IS NULL predicate
// on the read path, which is what makes /undo correct.
func TestSoftDeletedFoodLeavesTotals(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)
	repo := storage.NewFoodRepo(testPool)
	now := time.Now()
	day := u.LocalDate(now)

	entry, err := repo.Insert(ctx, &domain.FoodLog{
		UserID: u.ID, RecordedAt: now, LocalDate: day, MealType: domain.Lunch,
		PortionG: 300, Calories: ptrInt(600), Source: domain.SourceManual, Confirmed: true,
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}

	totals, err := repo.DayTotals(ctx, u.ID, day)
	if err != nil || totals.Calories != 600 {
		t.Fatalf("DayTotals = %+v, %v; want 600 kcal", totals, err)
	}

	if err := repo.SoftDelete(ctx, entry.ID, u.ID); err != nil {
		t.Fatalf("SoftDelete: %v", err)
	}

	totals, err = repo.DayTotals(ctx, u.ID, day)
	if err != nil {
		t.Fatalf("DayTotals: %v", err)
	}
	if totals.Calories != 0 || totals.Entries != 0 {
		t.Errorf("totals after a soft delete = %+v, want zero", totals)
	}
	if _, err := repo.ByID(ctx, entry.ID, u.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("ByID after a soft delete = %v, want ErrNotFound", err)
	}
}

// TestDailyTotalsUseLocalDate is the storage-level counterpart of the timezone
// fix: two entries either side of UTC midnight but on the same local evening
// must land on one local day.
func TestDailyTotalsUseLocalDate(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	u := mustUser(t, testPool, 1)
	repo := storage.NewFoodRepo(testPool)

	// 22:30 and 00:30 Amsterdam time on the night of 14–15 June: 20:30 UTC on
	// the 14th and 22:30 UTC on the 14th. Grouping by the UTC date would put
	// both on the 14th; by local date they are the 14th and the 15th.
	evening := time.Date(2026, 6, 14, 20, 30, 0, 0, time.UTC)
	afterMidnight := time.Date(2026, 6, 14, 22, 30, 0, 0, time.UTC)

	for _, at := range []time.Time{evening, afterMidnight} {
		if _, err := repo.Insert(ctx, &domain.FoodLog{
			UserID: u.ID, RecordedAt: at, LocalDate: u.LocalDate(at),
			MealType: domain.Snack, PortionG: 100, Calories: ptrInt(100),
			Source: domain.SourceManual, Confirmed: true,
		}); err != nil {
			t.Fatalf("Insert: %v", err)
		}
	}

	series, err := repo.DailyTotalsSince(ctx, u.ID, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("DailyTotalsSince: %v", err)
	}
	if len(series) != 2 {
		t.Fatalf("got %d days, want 2 — the entries straddle local midnight", len(series))
	}
	if got := series[0].Date.Format("2006-01-02"); got != "2026-06-14" {
		t.Errorf("first day = %s, want 2026-06-14", got)
	}
	if got := series[1].Date.Format("2006-01-02"); got != "2026-06-15" {
		t.Errorf("second day = %s, want 2026-06-15", got)
	}
}

// TestUserBootstrapSatisfiesForeignKeys is the regression test for the defect
// that made the previous build non-functional: log tables reference users(id),
// and nothing ever created the row.
func TestUserBootstrapSatisfiesForeignKeys(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const telegramID = 987654321
	u := mustUser(t, testPool, telegramID)
	if u.ID == telegramID {
		t.Fatal("the internal id must not be the Telegram id")
	}

	// A second contact returns the same row rather than creating another.
	again := mustUser(t, testPool, telegramID)
	if again.ID != u.ID {
		t.Errorf("EnsureUser created a second row: %d then %d", u.ID, again.ID)
	}

	now := time.Now()
	if _, err := storage.NewWeightRepo(testPool).Insert(ctx, &domain.WeightLog{
		UserID: u.ID, RecordedAt: now, LocalDate: u.LocalDate(now), WeightKg: 80,
	}); err != nil {
		t.Fatalf("a write for a bootstrapped user failed: %v", err)
	}

	// Writing with a Telegram id in place of the internal id is what the old
	// code did, and the foreign key rejects it.
	_, err := testPool.Exec(ctx, `
		INSERT INTO weight_logs (user_id, recorded_at, local_date, weight_kg)
		VALUES ($1, NOW(), CURRENT_DATE, 80)`, telegramID)
	if err == nil {
		t.Error("a write using the Telegram id as user_id was accepted; the foreign key should reject it")
	}
}

func TestBotStateCursorNeverGoesBackwards(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewBotStateRepo(testPool)

	if err := repo.SetLastUpdateID(ctx, 100); err != nil {
		t.Fatalf("SetLastUpdateID: %v", err)
	}
	if err := repo.SetLastUpdateID(ctx, 50); err != nil {
		t.Fatalf("SetLastUpdateID: %v", err)
	}

	got, err := repo.LastUpdateID(ctx)
	if err != nil {
		t.Fatalf("LastUpdateID: %v", err)
	}
	if got != 100 {
		t.Errorf("cursor = %d, want 100 — an out-of-order write must not rewind it", got)
	}
	if err := repo.SetLastUpdateID(ctx, 0); err != nil {
		t.Fatalf("reset: %v", err)
	}
}

// TestBtreeGistIsInstalled fails early and legibly if the deployment target
// lacks the extension, rather than leaving the exclusion constraint missing.
func TestBtreeGistIsInstalled(t *testing.T) {
	var installed bool
	err := testPool.QueryRow(context.Background(),
		`SELECT EXISTS(SELECT 1 FROM pg_extension WHERE extname = 'btree_gist')`).Scan(&installed)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !installed {
		t.Error("btree_gist is not installed; fasting_logs_no_overlap cannot exist without it")
	}
}

func ptrInt(v int) *int { return &v }
