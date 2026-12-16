package stagelabels

import "time"

// The stage-072 requeue budget (hivecommons/hive#21890) lives on the stage
// record, not in hub memory: the contributor relay that keeps failing a fix
// gets it back at most FixRequeueMaxRequeues times per head, spaced by
// FixRequeueInterval. The dashboard hub books every requeue here, so a hub
// restart — which empties the in-memory fix queue but persists the stage
// record — continues the count for an unchanged head instead of granting a
// fresh budget and re-dispatching a PR the relay never fixes
// (hivecommons/hive#24092). A new head still starts a fresh budget.

const (
	// FixRequeueMaxRequeues bounds how often one contributor PR head is put
	// back in the fix queue after losing its delivery.
	FixRequeueMaxRequeues = 3
	// FixRequeueInterval spaces those requeues, and keeps a PR whose fix
	// just finished out of the queue until the stage pass has seen the push.
	FixRequeueInterval = 15 * time.Minute
)

// TakeFixRequeue books one requeue of key for head when the record's budget
// allows it: never within FixRequeueInterval of the last requeue (or fix
// completion), and at most FixRequeueMaxRequeues per head. A new head starts
// a fresh budget. It returns false when there is no record to book against,
// the interval has not elapsed, or the head's budget is spent.
func (s *Store) TakeFixRequeue(key, head string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.items[key]
	if !ok {
		return false
	}
	if !r.FixRequeueAt.IsZero() && now.Sub(r.FixRequeueAt) < FixRequeueInterval {
		return false
	}
	if r.FixRequeueHead != head {
		r.FixRequeueHead, r.FixRequeueCount, r.FixRequeueAt = head, 0, time.Time{}
	}
	if r.FixRequeueCount >= FixRequeueMaxRequeues {
		return false
	}
	r.FixRequeueCount++
	r.FixRequeueAt = now
	s.items[key] = r
	s.dirty = true
	return true
}

// ExhaustFixRequeue spends key's whole budget for head: the relay gave up on
// it, so the stage engine's re-nudge or adoption takes it from here.
func (s *Store) ExhaustFixRequeue(key, head string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.items[key]
	if !ok {
		return
	}
	r.FixRequeueHead, r.FixRequeueCount, r.FixRequeueAt = head, FixRequeueMaxRequeues, now
	s.items[key] = r
	s.dirty = true
}

// HoldFixRequeue restarts key's requeue interval: its fix just finished, and
// the stage pass has yet to see the push move it out of 072. The head and
// count the budget already stands for are unchanged.
func (s *Store) HoldFixRequeue(key string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.items[key]
	if !ok {
		return
	}
	r.FixRequeueAt = now
	s.items[key] = r
	s.dirty = true
}

// ClearFixRequeue drops key's requeue budget: the PR left 072, merged or
// closed.
func (s *Store) ClearFixRequeue(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.items[key]
	if !ok || (r.FixRequeueHead == "" && r.FixRequeueCount == 0 && r.FixRequeueAt.IsZero()) {
		return
	}
	r.FixRequeueHead, r.FixRequeueCount, r.FixRequeueAt = "", 0, time.Time{}
	s.items[key] = r
	s.dirty = true
}

// FixRequeueExhausted reports whether key has no requeue left for head.
func (s *Store) FixRequeueExhausted(key, head string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.items[key]
	return ok && r.FixRequeueHead == head && r.FixRequeueCount >= FixRequeueMaxRequeues
}
