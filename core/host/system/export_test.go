package system

import "time"

// This file is compiled only into the test binary. It exposes white-box hooks
// for the external test package (the _test package's tests use them to build
// deterministic barriers; production code never sees them).

// PersistGen returns the current persist generation (the ownership token a
// Load read carries).
func (s *ReminderService) PersistGen() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistGen
}

// SetAfterLoadCapture, when set, is called by Load right after it captured
// the persist generation for its speculative read (outside s.mu).
func (s *ReminderService) SetAfterLoadCapture(fn func()) {
	s.mu.Lock()
	s.afterLoadCapture = fn
	s.mu.Unlock()
}

// PendingState returns (attempts, nextRetryAt) for a pending missed reminder.
func (s *ReminderService) PendingState(id string) (attempts int, nextRetryAt time.Time, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pm, has := s.pendingMissed[id]
	if !has {
		return 0, time.Time{}, false
	}
	return pm.attempts, pm.nextRetryAt, true
}
