package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/hive/pkg/fixqueue"
	"github.com/hivecommons/hive/pkg/stagelabels"
)

// Per-contributor capacity / in-flight / new-vs-rework on the fleet snapshot
// (hivecommons/hive#12502).

func reworkHub(t *testing.T) (*ContributeWSHub, *Server, *stagelabels.Store) {
	t.Helper()
	hub, srv := covK2Hub(t)
	srv.contributeHub = hub
	store := stagelabels.NewStore("", nil)
	hub.stageStore = store
	return hub, srv, store
}

func snapshotFor(t *testing.T, hub *ContributeWSHub, user string) FleetClanker {
	t.Helper()
	for _, c := range hub.FleetSnapshot().Clankers {
		if c.GitHubUsername == user {
			return c
		}
	}
	t.Fatalf("no clanker %q in snapshot", user)
	return FleetClanker{}
}

func TestFleetReworkCapacityDerivation(t *testing.T) {
	hub, srv, _ := reworkHub(t)
	srv.deps.Config.Contribute.MaxParallelFixes = 4
	now := time.Now()
	fixConn(hub, "none", nil, now)
	fixConn(hub, "one", fixCaps(capFixPRInterrupt), now)
	fixConn(hub, "three", &ContributorCapabilities{RelayCapabilities: []string{capFixPRInterrupt, capParallelSessions}, MaxParallelFixes: 2}, now)

	cases := map[string]struct {
		capacity int
		mode     string
	}{
		"none":  {0, string(fixqueue.ModePreempt)},
		"one":   {1, string(fixqueue.ModePreempt)},
		"three": {3, string(fixqueue.ModeSpawn)},
	}
	for user, want := range cases {
		c := snapshotFor(t, hub, user)
		if c.ParallelCapacity != want.capacity || c.FixMode != want.mode {
			t.Errorf("%s: capacity=%d mode=%q, want %d/%q", user, c.ParallelCapacity, c.FixMode, want.capacity, want.mode)
		}
		if len(c.InFlight) != 0 || c.PendingRework != 0 || c.FixQueueDepth != 0 {
			t.Errorf("%s: idle relay should have no work: %+v", user, c.FleetRework)
		}
	}
}

func TestFleetReworkInFlightMixedNewAndRework(t *testing.T) {
	hub, srv, store := reworkHub(t)
	srv.deps.Config.Contribute.MaxParallelFixes = 4
	got := captureFixDispatch(hub)
	now := time.Now()
	c := fixConn(hub, "bob", &ContributorCapabilities{RelayCapabilities: []string{capFixPRInterrupt, capParallelSessions}, MaxParallelFixes: 2}, now)

	// Primary task: a fresh issue claim (the issue has an issue-stage label).
	store.Observe(stagelabels.Key("org/r", 100), stagelabels.Claimed, "")
	c.mu.Lock()
	c.currentTask = &WSTaskAssign{TaskID: "t-issue", Kind: "issue", Repo: "org/r", Number: 100, Title: "add thing", URL: "https://x/org/r/issues/100"}
	c.taskAssignedAt = now.Add(-10 * time.Minute)
	c.mu.Unlock()

	// Two red PRs → two spawned fix-pr sub-sessions beside the primary.
	for i, n := range []int{7, 8} {
		nd := fixNudge("r", n, "lint")
		nd.Author = "bob"
		nd.Reason = "check-failing:lint-" + string(rune('a'+i))
		store.Observe(stagelabels.Key("org/r", n), stagelabels.ReturnedToContributor, nd.Reason)
		store.NoteAuthor(stagelabels.Key("org/r", n), "bob")
		hub.Nudge(context.Background(), nd)
	}
	if len(*got) != 2 {
		t.Fatalf("expected 2 spawned fix dispatches, got %d", len(*got))
	}

	fc := snapshotFor(t, hub, "bob")
	if fc.ParallelCapacity != 3 || fc.FixMode != "spawn" {
		t.Fatalf("capacity: %+v", fc.FleetRework)
	}
	if len(fc.InFlight) != 3 {
		t.Fatalf("want 3 in-flight items (primary + 2 fixes), got %+v", fc.InFlight)
	}
	primary := fc.InFlight[0]
	if primary.Kind != FleetWorkKindNew || primary.TaskKind != "issue" || primary.Number != 100 || primary.Stage != stagelabels.Claimed.Label() || primary.StartedAt == "" {
		t.Fatalf("primary item: %+v", primary)
	}
	for _, it := range fc.InFlight[1:] {
		if it.Kind != FleetWorkKindRework || it.TaskKind != taskKindFixPR || it.Mode != "spawn" || it.Stage != stagelabels.ReturnedToContributor.Label() || it.StartedAt == "" || it.URL == "" {
			t.Fatalf("fix item: %+v", it)
		}
	}
	if fc.InFlight[1].Number != 7 || fc.InFlight[2].Number != 8 {
		t.Fatalf("fix items should be ordered by task id: %+v", fc.InFlight[1:])
	}
	// Both red PRs are dispatched: nothing is pending or queued.
	if fc.PendingRework != 0 || fc.FixQueueDepth != 0 || len(fc.PendingReworkPRs) != 0 {
		t.Fatalf("dispatched PRs must not count as pending: %+v", fc.FleetRework)
	}

	// A primary task whose target sits in a repair stage is REWORK even
	// though it is not a fix-pr task (e.g. the relay resumed on its own PR).
	store.Observe(stagelabels.Key("org/r", 100), stagelabels.Fixing, "check-failing:unit")
	if fc = snapshotFor(t, hub, "bob"); fc.InFlight[0].Kind != FleetWorkKindRework || fc.InFlight[0].Stage != stagelabels.Fixing.Label() {
		t.Fatalf("repair-stage primary should be rework: %+v", fc.InFlight[0])
	}

	// Stale connection: in-flight hidden, capacity still reported.
	c.mu.Lock()
	c.lastPong = now.Add(-2 * wsHeartbeatTimeout)
	c.mu.Unlock()
	if fc = snapshotFor(t, hub, "bob"); !fc.Stale || len(fc.InFlight) != 0 || fc.ParallelCapacity != 3 {
		t.Fatalf("stale: %+v", fc.FleetRework)
	}
}

func TestFleetReworkPendingDerivedFromStageStoreAndQueue(t *testing.T) {
	hub, _, store := reworkHub(t)
	got := captureFixDispatch(hub)
	now := time.Now()
	// Relay understands fix-pr, single session: capacity 1 / preempt. It is
	// running a primary task, so a fix interrupts it.
	c := fixConn(hub, "alice", fixCaps(capFixPRInterrupt), now)
	c.currentTask = &WSTaskAssign{TaskID: "t-issue", Kind: "issue", Repo: "org/r", Number: 100}

	// Three PRs returned to alice last cycle, remembered by the stage store
	// (this is what survives a hub restart); one of them is also queued in
	// the fix scheduler with a known cause; a fourth is bob's.
	for _, n := range []int{1, 2, 3} {
		store.Observe(stagelabels.Key("org/r", n), stagelabels.ReturnedToContributor, "check-failing:build")
		store.NoteAuthor(stagelabels.Key("org/r", n), "Alice")
	}
	store.Observe(stagelabels.Key("org/r", 9), stagelabels.ReturnedToContributor, "conflicting")
	store.NoteAuthor(stagelabels.Key("org/r", 9), "bob")
	store.Observe(stagelabels.Key("org/r", 5), stagelabels.ReviewPending, "")
	store.NoteAuthor(stagelabels.Key("org/r", 5), "alice")

	// First nudge preempts (dispatched, in flight); second queues.
	hub.Nudge(context.Background(), fixNudge("r", 1, "build"))
	hub.Nudge(context.Background(), fixNudge("r", 2, "build"))
	if len(*got) != 1 {
		t.Fatalf("one preempt dispatch expected, got %d", len(*got))
	}

	fc := snapshotFor(t, hub, "alice")
	if fc.ParallelCapacity != 1 || fc.FixMode != "preempt" {
		t.Fatalf("capacity: %+v", fc.FleetRework)
	}
	if len(fc.InFlight) != 2 || fc.InFlight[0].Number != 100 || fc.InFlight[1].Number != 1 || fc.InFlight[1].Kind != FleetWorkKindRework || fc.InFlight[1].Mode != "preempt" {
		t.Fatalf("in flight: %+v", fc.InFlight)
	}
	if fc.FixQueueDepth != 1 {
		t.Fatalf("fix_queue_depth: %+v", fc.FleetRework)
	}
	// Pending = {1,2,3} ∪ {2 queued} − {1 in flight} = {2,3}; bob's #9 and the
	// review-pending #5 are excluded.
	if fc.PendingRework != 2 || len(fc.PendingReworkPRs) != 2 {
		t.Fatalf("pending_rework: %+v", fc.FleetRework)
	}
	if fc.PendingReworkPRs[0].Number != 2 || fc.PendingReworkPRs[0].Cause != "build" || fc.PendingReworkPRs[0].URL == "" ||
		fc.PendingReworkPRs[1].Number != 3 || fc.PendingReworkPRs[1].Stage != stagelabels.ReturnedToContributor.Label() || fc.PendingReworkPRs[1].Since == "" {
		t.Fatalf("pending prs: %+v", fc.PendingReworkPRs)
	}

	// The fix completes: #1 leaves the queue. In preempt mode the resumed
	// primary is protected by the focus window, so #2 is NOT re-dispatched
	// until the next task boundary: the relay reads idle with {2,3} waiting
	// — exactly the "rework is not reaching the agent" tell.
	taskID := (*got)[0].TaskID
	if !hub.completeFixTask(c, taskID, "") {
		t.Fatal("completeFixTask should settle the dispatched fix")
	}
	// The resumed primary then ends too; nothing re-dispatches before the
	// relay's next ready.
	c.mu.Lock()
	c.currentTask = nil
	c.mu.Unlock()
	store.Observe(stagelabels.Key("org/r", 1), stagelabels.ReviewPending, "")
	fc = snapshotFor(t, hub, "alice")
	if fc.PendingRework != 2 || len(fc.InFlight) != 0 || fc.FixQueueDepth != 1 || fc.PendingReworkPRs[0].Number != 2 || fc.PendingReworkPRs[1].Number != 3 {
		t.Fatalf("after completion: %+v", fc.FleetRework)
	}

	// The JSON the Operations page reads carries every new field.
	raw, err := json.Marshal(fc)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"parallel_capacity", "fix_mode", "fix_queue_depth", "pending_rework", "pending_rework_prs"} {
		if _, ok := m[k]; !ok {
			t.Errorf("fleet JSON missing %q: %s", k, raw)
		}
	}
	if m["pending_rework"] != float64(2) || m["parallel_capacity"] != float64(1) || m["fix_queue_depth"] != float64(1) {
		t.Fatalf("json values: %s", raw)
	}
	if _, ok := m["in_flight"]; ok {
		t.Fatalf("idle relay must omit in_flight: %s", raw)
	}
}

func TestFleetReworkSplitStageKey(t *testing.T) {
	if r, n := splitStageKey("acme/widget#42"); r != "acme/widget" || n != 42 {
		t.Fatalf("got %q %d", r, n)
	}
	for _, bad := range []string{"", "acme/widget", "acme/widget#", "acme/widget#x1"} {
		if r, n := splitStageKey(bad); r != "" || n != 0 {
			t.Errorf("%q: got %q %d", bad, r, n)
		}
	}
}

// TestFleetReworkHandlerCarriesFields pins the HTTP boundary: the fields ride
// on the same /api/contribute/fleet payload the Operations page polls.
func TestFleetReworkHandlerCarriesFields(t *testing.T) {
	hub, srv, store := reworkHub(t)
	fixConn(hub, "alice", fixCaps(capFixPRInterrupt), time.Now())
	store.Observe(stagelabels.Key("org/r", 3), stagelabels.ReturnedToContributor, "conflicting")
	store.NoteAuthor(stagelabels.Key("org/r", 3), "alice")

	req := httptest.NewRequest(http.MethodGet, "/api/contribute/fleet", nil)
	rec := httptest.NewRecorder()
	srv.handleContributeFleet(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var resp struct {
		Clankers []FleetClanker `json:"clankers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Clankers) != 1 || resp.Clankers[0].PendingRework != 1 || resp.Clankers[0].ParallelCapacity != 1 {
		t.Fatalf("fleet payload: %s", rec.Body.String())
	}
}

// TestOpsClankerRowRendersCapacityAndRework runs the real renderClankers with
// a minimal DOM and checks the row markup the operator sees: the Now block
// with NEW/REWORK badges, the setup line, alert block, and details block.
func TestOpsClankerRowRendersCapacityAndRework(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is required")
	}
	body := opsPageBody(t)
	for _, want := range []string{
		"function clankerNowBlock(c){",
		"function clankerSetupLine(c){",
		"function clankerAlertBlock(c,key){",
		"function clankerDetailsBlock(c,key){",
		"function clankerAdminRow(c,user,key){",
		"function stageLabel(slug){",
		".work-kind.new{",
		".work-kind.rework{",
		".clanker-now-item{",
		".clanker-setup-line{",
		".clanker-alerts{",
		".clanker-details{",
		".clanker-admin-menu{",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("operations page missing %q", want)
		}
	}
	script := `
const assert = require('node:assert/strict');
var ccDeferredClankers = null, ccKnownClankers = {}, adminEnabled = true, ccOpenPanes = {};
const fleet = { querySelector() { return null; }, set innerHTML(v) { this.html = v; } };
const document = { getElementById(id) { return id === 'clanker-list' ? fleet : {}; } };
function ccUpdateArmy() {}
function ccRenderInterestRoster() {}
function esc(s) { return String(s == null ? '' : s); }
function rel() { return '5m ago'; }
function tierBadge() { return ''; }
function ccAdvisorLabel() { return ''; }
function ccPrewalkLabel() { return ''; }
function ccModelWithSource() { return 'gpt-6.2-sol'; }
function ccEffortWithSource() { return 'high · observed'; }
function capabilityLine() { return ''; }
function protocolLine() { return ''; }
function knowledgeLine() { return ''; }
function clankerInterestsLine() { return ''; }
function clankerFailureLine() { return ''; }
function clankerPaneBlock() { return ''; }
function ccPaneSelectionActive() { return false; }
function ccPaneScrollsRead() { return {}; }
function ccPaneScrollsRestore() {}
function ccIssueURL(item) { return item && item.url ? item.url : (item && item.repo && item.number ? 'https://github.com/' + item.repo + '/issues/' + item.number : ''); }
function ccIssueLinkHTML(item, label, extra) { var u = ccIssueURL(item); return u ? '<a class="cc-issue-link ' + (extra||'') + '" href="' + u + '">' + label + '</a>' : '<span>' + label + '</span>'; }
function ccConsoleLinks(user, task) {
  if(!user) return '';
  var q = '/api/logs/read?source=contributor-console&contributor=' + encodeURIComponent(user) + (task ? '&task=' + encodeURIComponent(task) : '');
  return 'console diagnostics: <a href="' + esc(q + '&format=text') + '" target="_blank" rel="noopener noreferrer">view</a> &middot; <a href="' + esc(q + '&download=1&format=text') + '">download</a> &middot; <a href="' + esc(q + '&download=1&format=jsonl') + '">jsonl</a>';
}
function clankerActingAsControl() { return '<select></select>'; }
function ccOperatorMessageStatus() { return ''; }
function clankerAgentRoleGrantControl() { return ''; }
function idleReasonLabel(r) {
  var m={contribution_suspended:'contribution suspended',hub_not_ready:'hub not ready',
    no_matching_work:'no matching work',queue_empty:'queue empty',token_mint_failed:'token mint failed',
    tier_disabled:'tier disabled',concurrency_limit:'concurrency limit'};
  return m[r]||String(r).replace(/_/g,' ');
}
function stageLabel(slug){
  var map={
    'stage/010-actionable': 'actionable',
    'stage/020-claimed': 'claimed',
    'stage/030-in-progress': 'in progress',
    'stage/040-covered-by-pr': 'covered by PR',
    'stage/045-needs-decision': 'needs decision',
    'stage/050-ready-to-merge': 'ready to merge',
    'stage/060-merged': 'merged',
    'stage/070-returned': 'returned to contributor',
    'stage/072-returned-to-contributor': 'returned to contributor',
    'stage/074-adopted-by-hive': 'adopted by hive',
    'stage/080-done': 'done',
    'stage/090-blocked': 'blocked',
    'stage/095-archived': 'archived'
  };
  if(map[slug]) return map[slug];
  var m=slug.match(/^stage\/\d+-(.+)/);
  if(m) return m[1].replace(/-/g,' ');
  return slug;
}
` + jsFunc(t, body, "clankerWorkRef") + "\n" +
		jsFunc(t, body, "clankerNowBlock") + "\n" +
		jsFunc(t, body, "clankerSetupLine") + "\n" +
		jsFunc(t, body, "clankerAlertBlock") + "\n" +
		jsFunc(t, body, "clankerDetailsBlock") + "\n" +
		jsFunc(t, body, "clankerAdminRow") + "\n" +
		jsFunc(t, body, "renderClankers") + `
// Capacity 3, primary issue + two spawned fixes, nothing pending.
renderClankers([{github_username: 'bob', trust_tier: 'contributor', parallel_capacity: 3, fix_mode: 'spawn',
  current_task: {task_id: 't1', kind: 'issue', repo: 'org/r', number: 100},
  in_flight: [
    {task_id: 't1', kind: 'new', task_kind: 'issue', repo: 'org/r', number: 100, title: 'add thing', url: 'https://x/100', stage: 'stage/020-claimed', started_at: '2026-10-16T12:00:00Z'},
    {task_id: 'f1', kind: 'rework', task_kind: 'fix-pr', repo: 'org/r', number: 7, url: 'https://x/7', stage: 'stage/072-returned-to-contributor', mode: 'spawn'},
    {task_id: 'f2', kind: 'rework', task_kind: 'fix-pr', repo: 'org/r', number: 8, url: 'https://x/8', stage: 'stage/072-returned-to-contributor', mode: 'spawn'}
  ], fix_queue_depth: 0, pending_rework: 0, contributor_id: 'cid-bob', model: 'gpt-6.2-sol', cli_backend: 'omp'}]);
let html = fleet.html;
// Now block: three items with badges
assert.equal((html.match(/class="work-kind new"/g) || []).length, 1, 'one NEW badge');
assert.equal((html.match(/class="work-kind rework"/g) || []).length, 2, 'two REWORK badges');
assert.match(html, /class="clanker-now-item"/, 'now item present');
assert.match(html, />NEW<\/span> <a class="cc-issue-link work-ref" href="https:\/\/x\/100">org\/r#100<\/a> <span class="clanker-now-title"[^>]*>add thing<\/span>/, 'primary now item');
// Primary item has no mode (only rework items have mode), so meta is "claimed · 5m ago"
assert.match(html, /class="clanker-now-meta">.*claimed.*5m ago/, 'now meta line with stage, since');
// Setup line: cli · model (with tooltip) · max parallel
assert.match(html, /class="clanker-setup-line">omp \u00b7 gpt-6\.2-sol .*max parallel 3 \u00b7 spawn/, 'setup line');
// Status pill
assert.match(html, /clanker-status working/, 'status pill is working');
// No idle, no awaiting rework
assert.doesNotMatch(html, /idle/, 'busy relay is not idle');

// Idle relay, capacity not advertised, two PRs returned and not dispatched.
renderClankers([{github_username: 'alice', parallel_capacity: 0, fix_mode: 'preempt', idle_reason: 'no_matching_work',
  fix_queue_depth: 1, pending_rework: 2,
  pending_rework_prs: [{repo: 'org/r', number: 2, cause: 'build', url: 'https://x/2'}, {repo: 'org/r', number: 3, stage: 'stage/072-returned-to-contributor'}], contributor_id: 'cid-alice'}]);
html = fleet.html;
// Now block shows pending rework
assert.match(html, /class="clanker-now-idle">/, 'now idle block present');
assert.match(html, /⚠.*2 PRs waiting for rework/, 'pending rework count in now block');
assert.match(html, /org\/r#2/, 'first PR linked in now block');
// Alert block should also show pending rework when working, but here idle so Now block covers it
assert.match(html, /clanker-status idle/, 'status pill is idle');

// Working relay with pending rework: alert block shows it
renderClankers([{github_username: 'erin', parallel_capacity: 1, fix_mode: 'preempt', fix_queue_depth: 1, pending_rework: 1,
  pending_rework_blocked: 'earlier fix dispatch fix-erin-1 is still booked in flight on a dropped connection; released at the relay\'s next ready',
  pending_rework_prs: [{repo: 'org/r', number: 9, url: 'https://x/9'}],
  in_flight: [{task_id: 't1', kind: 'new', repo: 'org/r', number: 10, title: 'working', url: 'https://x/10', stage: 'stage/030-in-progress', started_at: '2026-10-16T12:00:00Z'}],
  contributor_id: 'cid-erin', model: 'gpt-6.2-sol', cli_backend: 'omp'}]);
html = fleet.html;
assert.match(html, /class="clanker-alert"/, 'alert block present');
assert.match(html, /1 PR waiting for rework/, 'pending rework in alert block');
assert.match(html, /org\/r#9/, 'PR linked in alert block');
assert.match(html, /clanker-alert-detail/, 'alert detail disclosure present');

// Five pending: Now block shows count and first PR, Details block has run history
var five = [1,2,3,4,5].map(function(n){return {repo: 'org/r', number: n, url: 'https://x/' + n};});
renderClankers([{github_username: 'frank', fix_queue_depth: 5, pending_rework: 5, pending_rework_prs: five, contributor_id: 'cid-frank'}]);
html = fleet.html;
assert.match(html, /org\/r#1/, 'first PR linked in Now block');
assert.match(html, /5 PRs waiting for rework/, 'pending rework count in Now block');
// Details block should exist for Relay details
assert.match(html, /class="clanker-details"/, 'details block present');
assert.match(html, /Relay details/, 'details summary present');
assert.match(html, /data-role="runs"/, 'run history link in details');
ccOpenPanes['frank:details'] = true;
renderClankers([{github_username: 'frank', fix_queue_depth: 5, pending_rework: 5, pending_rework_prs: five, contributor_id: 'cid-frank'}]);
assert.match(fleet.html, /clanker-details" data-pane="frank:details" open>/, 'details stays open across re-renders');
delete ccOpenPanes['frank:details'];

// Idle, nothing pending: plain idle reason
renderClankers([{github_username: 'carol', idle_reason: 'no_matching_work', pending_rework: 0, contributor_id: 'cid-carol'}]);
html = fleet.html;
assert.match(html, /class="clanker-now-idle">idle: no matching work/, 'plain idle reason in now block');
assert.doesNotMatch(html, /awaiting rework/, 'no awaiting rework when none pending');

// Older hub without in_flight: falls back to current_task in Now block
renderClankers([{github_username: 'dan', current_task: {repo: 'org/r', number: 5}, contributor_id: 'cid-dan'}]);
assert.match(fleet.html, /class="clanker-now-item"/, 'legacy current_task renders as now item');
assert.match(fleet.html, /org\/r#5/, 'legacy current_task PR link present');

// Admin row: Message, Tier dropdown, Acting as, ⋯ menu with Revoke/Remove
assert.match(html, /data-role="message"/, 'Message button present');
assert.match(html, /data-role="tier"/, 'Tier dropdown present');
assert.match(html, /Acting as/, 'Acting as label present');
assert.match(html, /class="clanker-admin-menu"/, 'admin menu present');
assert.match(html, /data-role="revoke"/, 'Revoke in menu');
assert.match(html, /data-role="remove"/, 'Remove in menu');
assert.match(html, /data-ux-tier="admin"/, 'ux-tier attribute present');
`
	out, err := exec.Command("node", "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("clanker row render: %v\n%s", err, out)
	}
}

// hivecommons/hive#12527: a stale relay with an unanswered nudge shows its
// 072 PRs as "adopting (contributor offline)"; once stage 074 took a PR over
// it is listed as "adopted by hive". A live relay shows no state.
func TestFleetReworkAdoptionState(t *testing.T) {
	hub, _, store := reworkHub(t)
	now := time.Now()
	c := fixConn(hub, "alice", fixCaps(capFixPRInterrupt), now)
	store.Observe(stagelabels.Key("org/r", 1), stagelabels.ReturnedToContributor, "check-failing:build")
	store.NoteAuthor(stagelabels.Key("org/r", 1), "alice")
	store.MarkNudged(stagelabels.Key("org/r", 1), "aaa", 1, true, now)
	store.Observe(stagelabels.Key("org/r", 2), stagelabels.ReturnedToContributor, "check-failing:build")
	store.NoteAuthor(stagelabels.Key("org/r", 2), "alice")
	store.Observe(stagelabels.Key("org/r", 3), stagelabels.AdoptedByHive, "check-failing:build")
	store.NoteAuthor(stagelabels.Key("org/r", 3), "alice")

	fc := snapshotFor(t, hub, "alice")
	// The 074 PR is the hive's now: not listed, not counted.
	if fc.Stale || fc.PendingRework != 2 || len(fc.PendingReworkPRs) != 2 {
		t.Fatalf("live: %+v", fc.FleetRework)
	}
	byNumber := map[int]FleetReworkPR{}
	for _, pr := range fc.PendingReworkPRs {
		byNumber[pr.Number] = pr
	}
	if _, adopted := byNumber[3]; adopted || byNumber[1].State != "" || byNumber[2].State != "" {
		t.Fatalf("live states: %+v", fc.PendingReworkPRs)
	}

	c.mu.Lock()
	c.lastPong = now.Add(-2 * wsHeartbeatTimeout)
	c.mu.Unlock()
	fc = snapshotFor(t, hub, "alice")
	if !fc.Stale {
		t.Fatalf("stale: %+v", fc.FleetRework)
	}
	byNumber = map[int]FleetReworkPR{}
	for _, pr := range fc.PendingReworkPRs {
		byNumber[pr.Number] = pr
	}
	// Nudged and unanswered → adopting; never nudged → plain 072; 074 → gone.
	if _, adopted := byNumber[3]; adopted || byNumber[1].State != FleetReworkStateAdopting || byNumber[2].State != "" {
		t.Fatalf("stale states: %+v", fc.PendingReworkPRs)
	}
	if fc.PendingReworkBlocked != FleetReworkBlockedOffline {
		t.Fatalf("offline relay must say so: %q", fc.PendingReworkBlocked)
	}
	raw, _ := json.Marshal(fc.PendingReworkPRs)
	if !strings.Contains(string(raw), `"state":"adopting (contributor offline)"`) {
		t.Fatalf("json: %s", raw)
	}
}

// Presence feeds the stage engine's offline-adoption rule: registered iff a
// profile or connection exists, online iff a heartbeat is within the window,
// last_seen = freshest heartbeat.
func TestContributeHubPresence(t *testing.T) {
	hub, _, _ := reworkHub(t)
	now := time.Now()
	if p := hub.Presence(context.Background(), "nobody"); p.Registered || p.Online || !p.LastSeen.IsZero() {
		t.Fatalf("unknown user: %+v", p)
	}
	c := fixConn(hub, "alice", fixCaps(capFixPRInterrupt), now)
	p := hub.Presence(context.Background(), "alice")
	if !p.Registered || !p.Online || p.LastSeen.IsZero() {
		t.Fatalf("live relay: %+v", p)
	}
	// Online follows the stage presence window (15m default), not the
	// 4s-tick WS heartbeat: a relay silent past the window is offline.
	gone := now.Add(-hub.presenceWindow() - time.Minute)
	c.mu.Lock()
	c.lastPong = gone
	c.mu.Unlock()
	p = hub.Presence(context.Background(), "alice")
	if !p.Registered || p.Online || !p.LastSeen.Equal(gone) {
		t.Fatalf("offline relay: %+v", p)
	}
}

// Only the contributor's OPEN PRs are their rework: a PR the forge cache
// reports merged or closed, or a stage-store record the lane stopped
// observing, is dropped from the count and (when queued) from the fix
// queue, so the relay is never handed a fix for a PR that is gone.
func TestFleetReworkDropsMergedClosedAndUnobserved(t *testing.T) {
	hub, _, store := reworkHub(t)
	now := time.Now()
	fixConn(hub, "alice", fixCaps(capFixPRInterrupt), now)

	closed := map[string]bool{"org/r#2": true, "org/r#3": true}
	hub.prOpenFn = func(repo string, number int) (bool, bool) {
		k := fixqueue.Key(repo, number)
		if closed[k] {
			return false, true
		}
		if k == "org/r#1" {
			return true, true
		}
		return false, false
	}
	for _, n := range []int{1, 2, 3, 4} {
		store.Observe(stagelabels.Key("org/r", n), stagelabels.ReturnedToContributor, "check-failing:build")
		store.NoteAuthor(stagelabels.Key("org/r", n), "alice")
	}
	// Queue #2 (closed) and #4 (unknown to the cache, fresh in the store).
	hub.fixQueue().Enqueue("alice", fixqueue.Item{Repo: "org/r", Number: 2, Title: "closed"})
	hub.fixQueue().Enqueue("alice", fixqueue.Item{Repo: "org/r", Number: 4, Title: "open"})
	hub.rememberFixOwner("alice", "org/r#2")
	hub.rememberFixOwner("alice", "org/r#4")

	fc := snapshotFor(t, hub, "alice")
	got := map[int]bool{}
	for _, pr := range fc.PendingReworkPRs {
		got[pr.Number] = true
	}
	if fc.PendingRework != 2 || !got[1] || !got[4] || got[2] || got[3] {
		t.Fatalf("pending: %+v", fc.FleetRework)
	}
	if fc.FixQueueDepth != 1 {
		t.Fatalf("closed PR must leave the fix queue: %+v", fc.FleetRework)
	}
	if q := hub.fixQueue().Queued("alice"); len(q) != 1 || q[0].Number != 4 {
		t.Fatalf("scheduler still holds the closed PR: %+v", q)
	}
	if fc.PendingReworkBlocked != FleetReworkBlockedAwaitReady {
		t.Fatalf("idle relay with a queued fix waits for ready: %q", fc.PendingReworkBlocked)
	}
}

// A stage-store record the lane has not re-observed within
// pendingReworkUnseenBound describes a PR that left the open listing.
func TestFleetReworkDropsRecordTheLaneStoppedObserving(t *testing.T) {
	hub, _, _ := reworkHub(t)
	now := time.Now()
	fixConn(hub, "alice", fixCaps(capFixPRInterrupt), now)
	clock := now.Add(-2 * pendingReworkUnseenBound)
	store := stagelabels.NewStore("", func() time.Time { return clock })
	hub.stageStore = store
	store.Observe(stagelabels.Key("org/r", 1), stagelabels.ReturnedToContributor, "check-failing:build")
	store.NoteAuthor(stagelabels.Key("org/r", 1), "alice")
	clock = now
	store.Observe(stagelabels.Key("org/r", 2), stagelabels.ReturnedToContributor, "check-failing:build")
	store.NoteAuthor(stagelabels.Key("org/r", 2), "alice")

	fc := snapshotFor(t, hub, "alice")
	if fc.PendingRework != 1 || fc.PendingReworkPRs[0].Number != 2 {
		t.Fatalf("unobserved #1 must be dropped: %+v", fc.FleetRework)
	}
	// With no fix queue entry the relay's next ready requeues it
	// (hivecommons/hive#21890).
	if fc.PendingReworkBlocked != FleetReworkBlockedLostDelivery {
		t.Fatalf("block reason: %q", fc.PendingReworkBlocked)
	}
}

// A fix dispatched to a socket that then dropped stays booked in the
// scheduler with nobody holding it: capacity 1 is "busy" for good, so the
// relay is served nothing — not the fix, not new work. The snapshot names
// the orphan, and the relay's next `ready` releases and re-dispatches it.
func TestFleetReworkOrphanedDispatchIsNamedAndReleasedAtReady(t *testing.T) {
	hub, _, store := reworkHub(t)
	got := captureFixDispatch(hub)
	now := time.Now()
	c := fixConn(hub, "alice", fixCaps(capFixPRInterrupt), now)
	store.Observe(stagelabels.Key("org/r", 1), stagelabels.ReturnedToContributor, "check-failing:build")
	store.NoteAuthor(stagelabels.Key("org/r", 1), "alice")
	hub.Nudge(context.Background(), fixNudge("r", 1, "build"))
	if len(*got) != 1 {
		t.Fatalf("preempt dispatch expected, got %d", len(*got))
	}
	orphanID := (*got)[0].TaskID

	// The socket that took the fix dies; the relay comes back on a new one.
	hub.mu.Lock()
	delete(hub.connections, c.connID)
	hub.mu.Unlock()
	c2 := fixConn(hub, "alice", fixCaps(capFixPRInterrupt), now.Add(time.Second))
	c2.lastIdleReason = taskUnavailableFixInFlight

	// Another red PR queues behind the orphan.
	hub.Nudge(context.Background(), fixNudge("r", 2, "lint"))
	fc := snapshotFor(t, hub, "alice")
	if fc.PendingRework != 1 || fc.PendingReworkPRs[0].Number != 2 || len(fc.InFlight) != 0 {
		t.Fatalf("pending: %+v", fc.FleetRework)
	}
	want := fmt.Sprintf(FleetReworkBlockedOrphan, orphanID) + "; relay last reported idle: " + taskUnavailableFixInFlight
	if fc.PendingReworkBlocked != want {
		t.Fatalf("block reason:\n got %q\nwant %q", fc.PendingReworkBlocked, want)
	}

	// `ready` on the new socket: the orphan is released (no attempt counted)
	// and the queue head goes out as a boundary fix.
	msg := hub.selectFixTask(c2)
	if msg == nil || msg.Kind != taskKindFixPR || msg.Mode != "boundary" {
		t.Fatalf("boundary fix expected after release: %+v", msg)
	}
	if n := len(hub.fixQueue().InFlight("alice")); n != 1 {
		t.Fatalf("exactly the new dispatch in flight, got %d", n)
	}
	for _, it := range hub.fixQueue().Queued("alice") {
		if it.Attempts != 0 {
			t.Fatalf("release must not count an attempt: %+v", it)
		}
	}
}

// A relay that finished a fix handed out on an earlier socket reports
// task_complete on the new one; the scheduler settles it all the same.
func TestFleetReworkCompleteFixOnReconnectedSocket(t *testing.T) {
	hub, _, _ := reworkHub(t)
	got := captureFixDispatch(hub)
	now := time.Now()
	c := fixConn(hub, "alice", fixCaps(capFixPRInterrupt), now)
	hub.Nudge(context.Background(), fixNudge("r", 1, "build"))
	if len(*got) != 1 {
		t.Fatalf("preempt dispatch expected, got %d", len(*got))
	}
	hub.mu.Lock()
	delete(hub.connections, c.connID)
	hub.mu.Unlock()
	c2 := fixConn(hub, "alice", fixCaps(capFixPRInterrupt), now.Add(time.Second))
	if !hub.completeFixTask(c2, (*got)[0].TaskID, "") {
		t.Fatal("completion on the new socket must settle the scheduler's dispatch")
	}
	if st := hub.FixQueueStatus("alice"); st.InFlight != 0 || st.Queued != 0 {
		t.Fatalf("dispatch should be settled: %+v", st)
	}
	if hub.completeFixTask(c2, "fix-alice-999", "") {
		t.Fatal("an unknown task id is not a fix task")
	}
}

// A repository whose display name is short ("hive") must still queue the
// fix under the canonical owner/repo, so the in-flight fix suppresses the
// stage store's owner/repo#N record (hivecommons/hive#21984).
func TestFleetReworkNudgeUsesCanonicalRepoNotDisplay(t *testing.T) {
	hub, _, store := reworkHub(t)
	got := captureFixDispatch(hub)
	now := time.Now()
	fixConn(hub, "alice", fixCaps(capFixPRInterrupt), now)
	store.Observe(stagelabels.Key("hivecommons/hive", 21983), stagelabels.ReturnedToContributor, "check-failing:build")
	store.NoteAuthor(stagelabels.Key("hivecommons/hive", 21983), "alice")

	nd := fixNudge("hive", 21983, "build")
	nd.Owner = "hivecommons"
	nd.Display = "hive"
	hub.Nudge(context.Background(), nd)
	if len(*got) != 1 {
		t.Fatalf("preempt dispatch expected, got %d", len(*got))
	}
	if repo := (*got)[0].Repo; repo != "hivecommons/hive" {
		t.Fatalf("fix task repo = %q, want hivecommons/hive", repo)
	}
	inFlight := hub.fixQueue().InFlight("alice")
	if len(inFlight) != 1 || len(inFlight[0].Items) != 1 || inFlight[0].Items[0].Repo != "hivecommons/hive" {
		t.Fatalf("in-flight fix item: %+v", inFlight)
	}

	fc := snapshotFor(t, hub, "alice")
	if fc.PendingRework != 0 || len(fc.PendingReworkPRs) != 0 || fc.PendingReworkBlocked != "" {
		t.Fatalf("in-flight fix must not read as blocked pending rework: %+v", fc.FleetRework)
	}
}
