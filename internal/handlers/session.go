package handlers

import (
	"strconv"
	"sync"
	"time"
)

// chatState is the step of a multi-message conversation.
type chatState string

const (
	stateIdle chatState = ""

	stateWeightInput chatState = "weight_input"
	stateFoodText    chatState = "food_text"

	// Manual food entry wizard.
	stateFoodTitle    chatState = "food_title"
	stateFoodPortion  chatState = "food_portion"
	stateFoodCalories chatState = "food_calories"
	stateFoodProtein  chatState = "food_protein"
	stateFoodCarbs    chatState = "food_carbs"
	stateFoodFat      chatState = "food_fat"

	// Portion correction of a pending estimate.
	stateFoodPortionEdit chatState = "food_portion_edit"

	// Body measurement wizard.
	stateMeasureChest chatState = "measure_chest"
	stateMeasureWaist chatState = "measure_waist"
	stateMeasureHips  chatState = "measure_hips"
	stateMeasureBicep chatState = "measure_bicep"
	stateMeasureThigh chatState = "measure_thigh"

	// Medication wizard.
	stateMedName      chatState = "med_name"
	stateMedDosage    chatState = "med_dosage"
	stateMedUnit      chatState = "med_unit"
	stateMedFrequency chatState = "med_frequency"
	stateMedTimes     chatState = "med_times"
)

// Session is one user's conversation state.
//
// Data is a plain string map: values are small (ids, numbers, a title) and a
// string map is trivially copyable, which is what lets Get hand out a snapshot.
type Session struct {
	State   chatState
	Data    map[string]string
	Updated time.Time
}

// Num reads a numeric value previously stored in the session.
func (s Session) Num(key string) float64 {
	v, _ := strconv.ParseFloat(s.Data[key], 64)
	return v
}

// ID reads an int64 value previously stored in the session.
func (s Session) ID(key string) int64 {
	v, _ := strconv.ParseInt(s.Data[key], 10, 64)
	return v
}

// SessionStore holds conversation state in memory.
//
// Get returns a copy rather than a pointer into the store. The previous
// implementation handed out a shared *UserState whose map handlers mutated
// directly, which raced as soon as two updates for one user were processed
// concurrently.
//
// State is deliberately not persisted: it is worth nothing after a restart, and
// the bot runs as a single replica. Scaling out horizontally would need this
// moved to Redis or the database.
type SessionStore struct {
	mu       sync.Mutex
	sessions map[int64]Session
	ttl      time.Duration
	now      func() time.Time
}

// NewSessionStore builds a store that forgets sessions after ttl.
func NewSessionStore(ttl time.Duration, now func() time.Time) *SessionStore {
	if now == nil {
		now = time.Now
	}
	return &SessionStore{
		sessions: map[int64]Session{},
		ttl:      ttl,
		now:      now,
	}
}

// Get returns a snapshot of the user's session.
func (s *SessionStore) Get(userID int64) Session {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, ok := s.sessions[userID]
	if !ok {
		return Session{State: stateIdle, Data: map[string]string{}}
	}
	if s.now().Sub(sess.Updated) > s.ttl {
		delete(s.sessions, userID)
		return Session{State: stateIdle, Data: map[string]string{}}
	}

	data := make(map[string]string, len(sess.Data))
	for k, v := range sess.Data {
		data[k] = v
	}
	return Session{State: sess.State, Data: data, Updated: sess.Updated}
}

// Set advances the user to a new state, carrying data along.
func (s *SessionStore) Set(userID int64, state chatState, data map[string]string) {
	if data == nil {
		data = map[string]string{}
	}
	stored := make(map[string]string, len(data))
	for k, v := range data {
		stored[k] = v
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[userID] = Session{State: state, Data: stored, Updated: s.now()}
}

// Clear forgets the user's session.
func (s *SessionStore) Clear(userID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, userID)
}

// GC drops expired sessions until the done channel closes.
func (s *SessionStore) GC(done <-chan struct{}, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			s.sweep()
		}
	}
}

func (s *SessionStore) sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, sess := range s.sessions {
		if now.Sub(sess.Updated) > s.ttl {
			delete(s.sessions, id)
		}
	}
}
