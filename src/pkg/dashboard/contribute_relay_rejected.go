package dashboard

import (
	"sync"
	"time"

	"github.com/hivecommons/hive/pkg/agentaudit"
)

// relayRejectedWindow is how long repeated relay refusals with the same
// contributor, session, model, backend and reason are folded into a single
// relay_rejected audit row carrying their count (repires/hive-testbed#11).
// A relay refused a disallowed model retries more than once a second, so one
// row per refusal flooded the audit log with thousands of identical rows.
var relayRejectedWindow = time.Minute

// relayRejectedKey identifies one refusal stream: refusals differing in any
// field get their own row.
type relayRejectedKey struct {
	user    string
	agent   string
	session string
	model   string
	backend string
	reason  string
}

// relayRejectedEntry is one refusal stream's pending count within its open
// window.
type relayRejectedEntry struct {
	count int
}

// relayRejectedTracker folds repeated relay refusals into one audit row per
// key per window. The zero value is ready to use.
type relayRejectedTracker struct {
	mu      sync.Mutex
	pending map[relayRejectedKey]*relayRejectedEntry
}

// auditRelayRejected records a relay refusal, collapsed with repeats of the
// same refusal inside relayRejectedWindow. The first refusal opens the
// window; one relay_rejected row with the count and the refused model,
// backend and session is written when it closes. Model and backend are
// relay-supplied text and are sanitized before they reach the row; empty
// fields are dropped from the detail by agentaudit.Fields.
func (h *ContributeWSHub) auditRelayRejected(user, agent, model, backend, session, reason string) {
	if h == nil || user == "" {
		return
	}
	key := relayRejectedKey{
		user:    user,
		agent:   agent,
		session: sanitizeSessionLabel(session),
		model:   auditRelayText(model),
		backend: auditRelayText(backend),
		reason:  reason,
	}
	t := &h.relayRejects
	t.mu.Lock()
	if t.pending == nil {
		t.pending = make(map[relayRejectedKey]*relayRejectedEntry)
	}
	e, open := t.pending[key]
	if !open {
		e = &relayRejectedEntry{}
		t.pending[key] = e
	}
	e.count++
	t.mu.Unlock()
	if open {
		return
	}
	time.AfterFunc(relayRejectedWindow, func() {
		t.mu.Lock()
		done := t.pending[key]
		delete(t.pending, key)
		t.mu.Unlock()
		if done == nil {
			return
		}
		h.auditRelayAs(key.user, key.agent, agentaudit.AuditRelayRejected, nil,
			"reason", key.reason, "model", key.model, "backend", key.backend,
			"session", key.session, "count", done.count)
	})
}
