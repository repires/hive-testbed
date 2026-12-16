package stagelabels

import (
	"path/filepath"
	"testing"
	"time"
)

// The stage-072 requeue budget (hivecommons/hive#21890) is bounded per head
// and spaced by FixRequeueInterval, a new head starts a fresh budget, and
// every write that bookkeeping needs is a no-op on an unknown key.
func TestStoreFixRequeue(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	s := NewStore(filepath.Join(t.TempDir(), "stages.json"), func() time.Time { return t0 })
	key := Key("acme/widget", 7)
	s.Observe(key, ReturnedToContributor, "check-failing:build")

	if s.TakeFixRequeue("missing", "aaa", t0) {
		t.Fatal("TakeFixRequeue booked a requeue for an unknown key")
	}
	s.HoldFixRequeue("missing", t0)
	s.ExhaustFixRequeue("missing", "aaa", t0)
	s.ClearFixRequeue("missing")
	if s.Dirty() {
		t.Fatal("unknown keys marked the store dirty")
	}
	if s.FixRequeueExhausted("missing", "aaa") {
		t.Fatal("an unknown key reads as exhausted")
	}

	for i := range FixRequeueMaxRequeues {
		at := t0.Add(time.Duration(i) * FixRequeueInterval)
		if !s.TakeFixRequeue(key, "aaa", at) {
			t.Fatalf("requeue %d refused", i+1)
		}
		if s.TakeFixRequeue(key, "aaa", at.Add(time.Minute)) {
			t.Fatalf("requeue %d allowed inside the interval", i+2)
		}
	}
	if s.TakeFixRequeue(key, "aaa", t0.Add(4*FixRequeueInterval)) {
		t.Fatal("requeue allowed past the budget")
	}
	if !s.FixRequeueExhausted(key, "aaa") {
		t.Fatal("the spent budget is not reported exhausted")
	}
	if s.FixRequeueExhausted(key, "bbb") {
		t.Fatal("another head reads the budget of aaa")
	}

	// A new head starts a fresh budget and requeues at once.
	if !s.TakeFixRequeue(key, "bbb", t0.Add(4*FixRequeueInterval)) {
		t.Fatal("a new head must get a fresh budget")
	}
	r, _ := s.Get(key)
	if r.FixRequeueHead != "bbb" || r.FixRequeueCount != 1 || !r.FixRequeueAt.Equal(t0.Add(4*FixRequeueInterval)) {
		t.Fatalf("new head budget = %+v", r)
	}

	// A finished fix holds the PR out of the queue without spending budget.
	s.HoldFixRequeue(key, t0.Add(4*FixRequeueInterval+time.Minute))
	if r.FixRequeueCount != 1 || r.FixRequeueHead != "bbb" {
		t.Fatalf("hold changed the budget: %+v", r)
	}
	if s.TakeFixRequeue(key, "bbb", t0.Add(4*FixRequeueInterval+2*time.Minute)) {
		t.Fatal("requeue allowed inside the interval a finished fix restarted")
	}
	if !s.TakeFixRequeue(key, "bbb", t0.Add(4*FixRequeueInterval+FixRequeueInterval)) {
		t.Fatal("requeue refused once the held interval elapsed")
	}

	// The relay giving up spends the whole budget at once.
	s.ExhaustFixRequeue(key, "bbb", t0)
	if !s.FixRequeueExhausted(key, "bbb") {
		t.Fatal("the exhausted budget is not reported exhausted")
	}
	s.ClearFixRequeue(key)
	r, _ = s.Get(key)
	if r.FixRequeueHead != "" || r.FixRequeueCount != 0 || !r.FixRequeueAt.IsZero() {
		t.Fatalf("clear left %+v", r)
	}
	if s.FixRequeueExhausted(key, "bbb") {
		t.Fatal("a cleared budget reads as exhausted")
	}

	// The budget survives the round trip a hub restart makes.
	if !s.TakeFixRequeue(key, "ccc", t0) {
		t.Fatal("requeue refused on a fresh budget")
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	after := NewStore(s.path, nil)
	if err := after.Load(); err != nil {
		t.Fatal(err)
	}
	if r, _ := after.Get(key); r.FixRequeueHead != "ccc" || r.FixRequeueCount != 1 {
		t.Fatalf("reloaded store lost the partial budget: %+v", r)
	}
	for i := range FixRequeueMaxRequeues - 1 {
		if !after.TakeFixRequeue(key, "ccc", t0.Add(time.Duration(i+1)*FixRequeueInterval)) {
			t.Fatalf("reloaded requeue %d refused", i+1)
		}
	}
	if after.TakeFixRequeue(key, "ccc", t0.Add(FixRequeueMaxRequeues*FixRequeueInterval)) {
		t.Fatal("reloaded store granted a fresh budget")
	}
}
