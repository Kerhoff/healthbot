package handlers

import (
	"sync"
	"testing"
	"time"
)

// TestGetReturnsACopy is the regression test for the data race: the previous
// store handed out a shared *UserState and handlers mutated its map in place.
func TestGetReturnsACopy(t *testing.T) {
	store := NewSessionStore(time.Minute, time.Now)
	store.Set(1, stateFoodTitle, map[string]string{"title": "original"})

	got := store.Get(1)
	got.Data["title"] = "mutated"
	got.State = stateIdle

	fresh := store.Get(1)
	if fresh.Data["title"] != "original" {
		t.Errorf("stored value = %q, want %q — Get must not expose the stored map",
			fresh.Data["title"], "original")
	}
	if fresh.State != stateFoodTitle {
		t.Errorf("stored state = %q, want %q", fresh.State, stateFoodTitle)
	}
}

// TestSetCopiesTheCallersMap: a caller that keeps writing to the map it passed
// in must not be able to change what was stored.
func TestSetCopiesTheCallersMap(t *testing.T) {
	store := NewSessionStore(time.Minute, time.Now)

	data := map[string]string{"portion": "100"}
	store.Set(1, stateFoodPortion, data)
	data["portion"] = "999"

	if got := store.Get(1).Data["portion"]; got != "100" {
		t.Errorf("stored portion = %q, want 100", got)
	}
}

// TestConcurrentAccess is meaningful under -race, which CI runs.
func TestConcurrentAccess(t *testing.T) {
	store := NewSessionStore(time.Minute, time.Now)

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			userID := int64(n % 4)
			for j := 0; j < 50; j++ {
				sess := store.Get(userID)
				sess.Data["k"] = "v"
				store.Set(userID, stateFoodTitle, sess.Data)
				store.Get(userID)
			}
			if n%8 == 0 {
				store.Clear(userID)
			}
		}(i)
	}
	wg.Wait()
}

func TestSessionsExpire(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	store := NewSessionStore(10*time.Minute, clock)

	store.Set(1, stateWeightInput, nil)
	if got := store.Get(1).State; got != stateWeightInput {
		t.Fatalf("state = %q, want %q", got, stateWeightInput)
	}

	now = now.Add(11 * time.Minute)
	if got := store.Get(1).State; got != stateIdle {
		t.Errorf("state after expiry = %q, want idle", got)
	}
}

func TestSweepDropsExpiredSessions(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	store := NewSessionStore(time.Minute, func() time.Time { return now })

	store.Set(1, stateWeightInput, nil)
	store.Set(2, stateFoodTitle, nil)
	now = now.Add(2 * time.Minute)
	store.sweep()

	store.mu.Lock()
	remaining := len(store.sessions)
	store.mu.Unlock()

	if remaining != 0 {
		t.Errorf("%d sessions survived the sweep, want 0", remaining)
	}
}

func TestSessionAccessors(t *testing.T) {
	store := NewSessionStore(time.Minute, time.Now)
	store.Set(1, stateFoodPortion, map[string]string{
		"portion": "250.5",
		"food_id": "42",
		"junk":    "not a number",
	})

	sess := store.Get(1)
	if got := sess.Num("portion"); got != 250.5 {
		t.Errorf("Num(portion) = %v, want 250.5", got)
	}
	if got := sess.ID("food_id"); got != 42 {
		t.Errorf("ID(food_id) = %v, want 42", got)
	}
	if got := sess.Num("junk"); got != 0 {
		t.Errorf("Num on a non-numeric value = %v, want 0", got)
	}
	if got := sess.ID("missing"); got != 0 {
		t.Errorf("ID on a missing key = %v, want 0", got)
	}
}
