package github

import (
	"testing"

	"github.com/hivecommons/hive/pkg/stagelabels"
)

// runConsolidatedRootWorkDetailSweep sweeps a root the enumeration carried
// only as a WorkDetailsByRepo row (a work-detail row has no body) whose two
// children are both closed as completed. Nothing on the fake answers
// GET /issues/7 with a body, so the guard cannot read the directive off the
// issue: only the row can carry it.
func runConsolidatedRootWorkDetailSweep(t *testing.T, body string) (closed bool, res IssueStageResult) {
	t.Helper()
	resetParentReopenCacheForTest(t)
	fake := newIssueStageServer(t)
	c := issueStageTestClient(t, fake.srv, true)
	store := stagelabels.NewStore("", stageNow)
	store.Observe(stagelabels.Key("acme/widgets", 7), stagelabels.Actionable, "actionable")
	fake.mu.Lock()
	for _, n := range []int{3, 4} {
		fake.subIssues[7] = append(fake.subIssues[7], subIssueRef{Number: n, State: "closed", StateReason: IssueStateReasonCompleted})
		fake.closers[n] = 30 + n
	}
	fake.mu.Unlock()
	root := parentInput(&IssueChildren{Total: 2, Completed: 2}, stagelabels.Actionable.Label())
	root.Title = "Consolidated root"
	root.Body = body
	result := &ActionableResult{WorkDetailsByRepo: map[string]RepoWorkDetails{
		"acme/widgets": {Issues: []RepoWorkIssue{repoWorkIssueFromIssue(root, "claimed", "work detail only")}},
	}}
	res = syncSeeded(t, fake, c, result, store, stageNow())
	fake.mu.Lock()
	defer fake.mu.Unlock()
	_, closed = fake.closed[7]
	return closed, res
}

// A consolidated root reached only through a work-detail row keeps its
// directive: the enumeration reads it off the body and the row carries it,
// so closeDecomposedParent sees the marker without a second issue read and
// leaves the root for its own PR (hivecommons/hive#24210). The same row
// shape without the directive still closes, which is what the row carried
// before the fix.
func TestParentAutoClose_ConsolidatedRootOnWorkDetailRowStaysOpen(t *testing.T) {
	if closed, res := runConsolidatedRootWorkDetailSweep(t, "Root body\n\n"+BundleDirectiveMarker(BundleDirectiveConsolidate)); closed || res.ParentsClosed != 0 {
		t.Fatalf("consolidated root on a work-detail row: closed=%v res=%+v, want it kept open", closed, res)
	}
	if closed, res := runConsolidatedRootWorkDetailSweep(t, "Root body, no directive"); !closed || res.ParentsClosed != 1 {
		t.Fatalf("undirectived root on a work-detail row: closed=%v res=%+v, want it closed", closed, res)
	}
}

// The row builders derive the directive from the body, the way they derive
// SpekUmbrella (hivecommons/hive#24210).
func TestRepoWorkIssueCarriesBundleDirective(t *testing.T) {
	row := func(body string) RepoWorkIssue {
		return repoWorkIssueFromIssue(Issue{Number: 7, Body: body}, "claimed", "")
	}
	if got := row("Root\n\n<!-- hive:bundle consolidate -->").BundleDirective; got != BundleDirectiveConsolidate {
		t.Errorf("consolidated body: BundleDirective = %q, want %q", got, BundleDirectiveConsolidate)
	}
	if got := row("Root\n\n<!-- hive:bundle separate -->").BundleDirective; got != BundleDirectiveSeparate {
		t.Errorf("separate body: BundleDirective = %q, want %q", got, BundleDirectiveSeparate)
	}
	if got := row("Root body").BundleDirective; got != "" {
		t.Errorf("plain body: BundleDirective = %q, want \"\"", got)
	}
}
