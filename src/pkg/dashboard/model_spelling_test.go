package dashboard

import (
	"testing"
	"time"
)

// #4: a prewalk PR's bucket is the planner (HiveModel) while its executor
// is the prewalk executor; the executor's spelling must not land in the
// planner row's model_spellings.
func TestSummaryRowSpellingsExcludePrewalkExecutor(t *testing.T) {
	now := time.Now().UTC()
	prs := breadthPRs("claude-sonnet-5-5", "org/a", 1, 6, 6, []string{"alice"}, now)
	for i := range prs {
		prs[i].HivePrewalkPlanner = "claude-sonnet-5-5"
		prs[i].HivePrewalkExecutor = "gpt-5.6-luna"
	}
	got, _ := breadthSummary(t, prs, now)
	row := breadthRow(t, got, "claude-sonnet-5.5")
	for _, s := range row.ModelSpellings {
		if s == "gpt-5.6-luna" {
			t.Fatalf("claude-sonnet-5.5 spellings = %#v, executor spelling leaked in", row.ModelSpellings)
		}
	}
}

// #4: spellings that cannot fold safely keep their own row but point at
// the probable duplicate holding strictly more merged PRs; the main
// spelling is never annotated.
func TestSummaryRowProbableDuplicateOf(t *testing.T) {
	now := time.Now().UTC()
	prs := breadthPRs("ornith-1.5-35b-a3b-gguf-q6_k", "org/a", 1, 6, 6, []string{"alice"}, now)
	prs = append(prs, breadthPRs("ornith-1.5-35b-gguf-q6_k", "org/a", 100, 1, 1, []string{"alice"}, now)...)
	prs = append(prs, breadthPRs("ornith-1.5-35b-a3b-g6-k", "org/a", 200, 1, 1, []string{"alice"}, now)...)
	got, _ := breadthSummary(t, prs, now)

	main := breadthRow(t, got, "ornith-1.5-35b-a3b")
	if main.ProbableDuplicateOf != "" {
		t.Fatalf("main row probable_duplicate_of = %q, want empty", main.ProbableDuplicateOf)
	}
	for _, frag := range []string{"ornith-1.5-35b", "ornith-1.5-35b-a3b-g6-k"} {
		row := breadthRow(t, got, frag)
		if row.ProbableDuplicateOf != "ornith-1.5-35b-a3b" {
			t.Errorf("%s probable_duplicate_of = %q, want ornith-1.5-35b-a3b", frag, row.ProbableDuplicateOf)
		}
	}
}
