// Package modelfamily normalizes model identifiers and derives their vendor
// family. It has no dependencies so that pkg/config (review-model selection),
// pkg/review (swarm dispatch), pkg/github (attribution trailers) and
// pkg/evidence (accuracy bucketing) can all agree on one rule without an
// import cycle.
package modelfamily

import "strings"

// Unknown is the normalized value for an absent or placeholder model.
const Unknown = "unknown"

// Buckets the evidence accuracy card reports authors under. Any model whose
// family is not one of the named vendors lands in BucketOther; a PR with no
// model at all (a person) is BucketHuman.
const (
	BucketClaude = "claude"
	BucketGPT    = "gpt"
	BucketGemini = "gemini"
	BucketOther  = "other"
	BucketHuman  = "human"
)

// Normalize canonicalizes a model (or any attribution footer value):
// lowercase, strip quotes/backticks, drop bracketed suffixes such as
// "model[preview]". Empty and placeholder values become Unknown.
func Normalize(value string) string {
	v := strings.TrimSpace(strings.ToLower(value))
	v = strings.Trim(v, "`'\"“”‘’")
	if i := strings.Index(v, "["); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	v = strings.Trim(v, "`'\"“”‘’")
	switch v {
	case "", "auto", "<agent>", "<backend>", "<model>", "...", "…", "placeholder":
		return Unknown
	}
	return v
}

// Canonical folds the spellings one model arrives under into a single id so
// per-model statistics aggregate: Normalize, then drop a provider prefix
// ("openai-codex/gpt-6.1-sol" → "gpt-6.1-sol", "anthropic/claude-opus-5" →
// "claude-opus-5"), a ":variant" suffix ("gpt-5.6-sol:high" → "gpt-5.6-sol"),
// a dash between two digits ("claude-opus-5-5" → "claude-opus-5.5") and an
// effort tier a CLI bakes into the id ("gemini-4-neon-medium" →
// "gemini-4-neon", see tierSuffixes) and a trailing gguf quantization
// suffix ("ornith-1.5-35b-a3b-gguf-q6-k" → "ornith-1.5-35b-a3b", see
// StripQuantSuffix). Unknown stays Unknown.
func Canonical(model string) string {
	m := Normalize(model)
	if m == Unknown {
		return Unknown
	}
	m = StripQuantSuffix(stripTierSuffix(canonicalID(m)))
	if m == "" {
		return Unknown
	}
	return m
}

// tierSuffixes are the reasoning-effort tiers agy bakes into model ids
// ("gemini-4-neon-low" … "-xhigh"), which Canonical folds away. "max" is
// deliberately absent: it names distinct models ("qwen4-max",
// "gpt-5.1-codex-max"), not an effort tier of the base model.
var tierSuffixes = map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true}

// stripTierSuffix drops a trailing tierSuffixes segment from a canonical id
// when at least two segments remain, so a bare vendor-tier name such as
// "mistral-medium" keeps its own id.
func stripTierSuffix(id string) string {
	i := strings.LastIndex(id, "-")
	if i < 0 || !tierSuffixes[id[i+1:]] || !strings.Contains(id[:i], "-") {
		return id
	}
	return id[:i]
}

// StripQuantSuffix drops a trailing gguf quantization suffix from a
// dash-form id ("ornith-1.5-35b-a3b-gguf-q6-k" → "ornith-1.5-35b-a3b", a
// bare "-gguf" too) so quantizations of one model aggregate as one model
// in rankings (#4). It anchors on a "gguf" token: without one the tail is
// left alone, so a bare "-q4" name or a corrupt "-g6-k" tail is never
// silently merged — ProbableDuplicate links those instead.
func StripQuantSuffix(id string) string {
	parts := strings.Split(id, "-")
	g := -1
	for i, p := range parts {
		if p == "gguf" {
			g = i
		}
	}
	if g < 1 {
		return id
	}
	followers := parts[g+1:]
	if len(followers) > 3 {
		return id
	}
	for _, f := range followers {
		if !quantish(f) {
			return id
		}
	}
	return strings.Join(parts[:g], "-")
}

// quantish reports whether a token reads as a quantization level: q6,
// q6_k (the dashboard fold keeps the underscore), iq3, or a lone k/m/s
// size letter.
func quantish(tok string) bool {
	switch tok {
	case "k", "m", "s":
		return true
	}
	s := tok
	if len(s) > 1 && s[0] == 'i' {
		s = s[1:]
	}
	if len(s) < 2 || s[0] != 'q' || !isDigit(s[1]) {
		return false
	}
	for i := 2; i < len(s); i++ {
		if !isDigit(s[i]) && s[i] != '_' {
			return false
		}
	}
	return true
}

// ProbableDuplicate reports whether two canonical ids are very likely
// spellings of one model that no safe fold merges (#4): same first token,
// at least two shared tokens, and a symmetric difference of one or two
// tokens, every one of which reads as a variant token (a3b, g6, q6, gguf,
// k, m). Differing size tokens (9b vs 35b) or MoE tokens (a3b vs a5b) on
// the two sides veto the pair outright, so distinct dense/MoE or size
// siblings are never linked. Callers annotate; they do not merge on this.
func ProbableDuplicate(a, b string) bool {
	if a == b || a == "" || b == "" {
		return false
	}
	ta, tb := strings.Split(a, "-"), strings.Split(b, "-")
	if ta[0] != tb[0] {
		return false
	}
	sa, sb := tokenSet(ta), tokenSet(tb)
	shared, diff := 0, 0
	for t := range sa {
		if sb[t] {
			shared++
			continue
		}
		if !variantLike(t) {
			return false
		}
		diff++
	}
	for t := range sb {
		if sa[t] {
			continue
		}
		if !variantLike(t) {
			return false
		}
		diff++
	}
	if shared < 2 || diff < 1 || diff > 2 {
		return false
	}
	if va, okA := sizedValue(ta); okA {
		if vb, okB := sizedValue(tb); okB && va != vb {
			return false
		}
	}
	if va, okA := moeValue(ta); okA {
		if vb, okB := moeValue(tb); okB && va != vb {
			return false
		}
	}
	return true
}

func tokenSet(toks []string) map[string]bool {
	out := make(map[string]bool, len(toks))
	for _, t := range toks {
		out[t] = true
	}
	return out
}

// variantLike reports whether a token reads as a spelling-variant fragment
// rather than name-bearing text: an MoE active-size (a3b), a corrupt
// quant level (g6), a quant level (q6, iq3), gguf, or a lone k/m.
func variantLike(tok string) bool {
	switch tok {
	case "gguf", "k", "m":
		return true
	}
	if moeLike(tok) {
		return true
	}
	if len(tok) >= 2 && tok[0] == 'g' && allDigits(tok[1:]) {
		return true
	}
	if len(tok) >= 2 && tok[0] == 'q' && allDigits(tok[1:]) {
		return true
	}
	if len(tok) >= 3 && tok[0] == 'i' && tok[1] == 'q' && allDigits(tok[2:]) {
		return true
	}
	return false
}

// moeLike reports whether a token is an MoE active-parameter size (a3b).
func moeLike(tok string) bool {
	return len(tok) >= 3 && tok[0] == 'a' && tok[len(tok)-1] == 'b' && allDigits(tok[1:len(tok)-1])
}

func moeValue(toks []string) (string, bool) {
	for _, tok := range toks {
		if moeLike(tok) {
			return tok, true
		}
	}
	return "", false
}

// sizedValue returns the numeric part of the first size token (35b → "35",
// 1.5b → "1.5"), if any.
func sizedValue(toks []string) (string, bool) {
	for _, tok := range toks {
		if len(tok) < 2 || tok[len(tok)-1] != 'b' {
			continue
		}
		body := tok[:len(tok)-1]
		if body == "" || body[0] == '.' || body[len(body)-1] == '.' {
			continue
		}
		dots, ok := 0, true
		for i := range len(body) {
			switch {
			case body[i] == '.':
				dots++
			case !isDigit(body[i]):
				ok = false
			}
		}
		if ok && dots <= 1 {
			return body, true
		}
	}
	return "", false
}

// Auto is the canonical id and vendor of a runtime's auto-selected model:
// the harness picked, the hive was not told which.
const Auto = "auto"

// Resolved is the canonical reading of a raw model id.
type Resolved struct {
	// Canonical is the id spellings fold to ("claude-sonnet-5.5"); Auto for
	// a runtime auto-select; Unknown when nothing was reported.
	Canonical string
	// Vendor is the model's vendor family ("anthropic", "openai", ...),
	// inferred from the model name when the reported prefix is a CLI or
	// gateway ("openai-codex/", "aws/"); Auto for Auto, Unknown otherwise.
	Vendor string
	// Effort is the reasoning-effort label stripped from the id
	// ("gemini-3.8-flash-low" → "low", "gpt-5.6-sol:high" → "high"); empty
	// when none was reported.
	Effort string
}

// effortLabels are the reasoning-effort suffixes harnesses glue onto ids.
var effortLabels = map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true, "max": true}

// gateways are prefixes that name the CLI or routing layer, not the vendor,
// so they never become Resolved.Vendor.
var gateways = map[string]bool{
	"openai-codex": true, "github-copilot": true, "copilot": true, "openrouter": true, "aws": true, "bedrock": true,
	"vertex": true, "azure": true, "rits": true, "pi-claude-code-provider": true, "kilocode": true, "lab-worker": true,
	"stealth": true,
}

// vendorFamilies maps a canonical id's family (text before the first dash)
// to its vendor.
var vendorFamilies = map[string]string{
	"claude": "anthropic", "gpt": "openai", "o1": "openai", "o3": "openai", "o4": "openai", "codex": "openai",
	"gemini": "google", "gemma": "google", "granite": "ibm", "llama": "meta", "mistral": "mistral", "qwen": "alibaba",
	"deepseek": "deepseek", "grok": "xai", "kimi": "moonshot", "glm": "z-ai", "minimax": "minimax", "mimo": "xiaomi",
	"muse": "meta",
}

// cliAliasFamilies maps the bare model aliases a CLI accepts to the family of
// the models they resolve to: Claude Code's opus/sonnet/haiku/fable and the
// Gemini CLI's pro/flash/flash-lite. The CLI picks the concrete model, so the
// alias names no single id, but its family is fixed. Only an exact alias
// matches: a real id that merely contains the word ("gemini-2.5-pro",
// "gpt-5-pro") keeps its own family. "auto" is not here: it is ambiguous
// across backends and stays Unknown.
var cliAliasFamilies = map[string]string{
	"opus": BucketClaude, "sonnet": BucketClaude, "haiku": BucketClaude, "fable": BucketClaude,
	"pro": BucketGemini, "flash": BucketGemini, "flash-lite": BucketGemini,
}

// cliAliasFamily returns the family of a bare CLI alias (see cliAliasFamilies).
// A prefixed spelling counts only when the prefix is a CLI or gateway, or
// names the alias's own family or vendor ("anthropic/opus"); "acme/flash"
// is some other vendor's model and is left alone.
func cliAliasFamily(model string) (string, bool) {
	m := Normalize(model)
	if m == Unknown {
		return "", false
	}
	prefix := ""
	if i := strings.Index(m, "/"); i >= 0 {
		prefix = m[:i]
	}
	return aliasFamilyFor(canonicalID(m), prefix)
}

// aliasFamilyFor is cliAliasFamily on an already-canonical id and its
// provider prefix ("" when none).
func aliasFamilyFor(id, prefix string) (string, bool) {
	f, ok := cliAliasFamilies[id]
	if !ok {
		return "", false
	}
	if prefix != "" && !gateways[prefix] && prefix != f && prefix != vendorFamilies[f] {
		return "", false
	}
	return f, true
}

// canonicalOverrides are ids that do not follow the generic rules.
var canonicalOverrides = map[string]string{
	"sonnet": "claude-sonnet", "opus": "claude-opus", "haiku": "claude-haiku", "default": Auto,
}

// Resolve reads a raw model id into its canonical id, vendor and effort.
// reportedProvider is the vendor the harness claimed, if any; it is used
// only when the model name itself does not identify a vendor and it is not
// a CLI or gateway name.
func Resolve(model, reportedProvider string) Resolved {
	raw := strings.TrimSpace(strings.ToLower(model))
	raw = strings.Trim(raw, "`'\"“”‘’")
	if raw == Auto || raw == "default" {
		return Resolved{Canonical: Auto, Vendor: Auto}
	}
	m := Normalize(raw)
	if m == Unknown {
		return Resolved{Canonical: Unknown, Vendor: Unknown}
	}
	prefix := ""
	if i := strings.Index(m, "/"); i >= 0 {
		prefix = m[:i]
	}
	var effort string
	if i := strings.Index(m, ":"); i >= 0 {
		if effortLabels[m[i+1:]] {
			effort = m[i+1:]
		}
	}
	id := canonicalID(m)
	if parts := strings.Split(id, "-"); len(parts) > 1 && effortLabels[parts[len(parts)-1]] {
		if effort == "" {
			effort = parts[len(parts)-1]
		}
		id = strings.Join(parts[:len(parts)-1], "-")
	}
	if o, ok := canonicalOverrides[id]; ok {
		id = o
	}
	if id == "" {
		return Resolved{Canonical: Unknown, Vendor: Unknown, Effort: effort}
	}
	if id == Auto {
		return Resolved{Canonical: Auto, Vendor: Auto, Effort: effort}
	}
	vendor := Unknown
	family := id
	if i := strings.Index(id, "-"); i >= 0 {
		family = id[:i]
	}
	if v, ok := vendorFamilies[family]; ok {
		vendor = v
	} else if f, ok := aliasFamilyFor(id, prefix); ok {
		vendor = vendorFamilies[f]
	} else if prefix != "" && !gateways[prefix] {
		vendor = prefix
	} else if p := strings.TrimSpace(strings.ToLower(reportedProvider)); p != "" && p != Unknown && !gateways[p] {
		vendor = p
	}
	return Resolved{Canonical: id, Vendor: vendor, Effort: effort}
}

// canonicalID applies the spelling folds to an already-normalized id: drop
// path prefixes and ":variant", spaces and underscores to dashes, join
// consecutive all-digit segments with dots ("sonnet-5-5" → "sonnet-5.5" but
// "ornith-1.5-35b" stays), drop an 8-digit date stamp ("-20250929").
func canonicalID(m string) string {
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	if i := strings.Index(m, ":"); i >= 0 {
		m = m[:i]
	}
	m = strings.NewReplacer(" ", "-", "_", "-").Replace(m)
	for strings.Contains(m, "--") {
		m = strings.ReplaceAll(m, "--", "-")
	}
	parts := strings.Split(strings.Trim(m, "-"), "-")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		// A trailing dot is a reporting typo, not part of the id
		// ("gpt-6.2-sol." → "gpt-6.2-sol", #4).
		p = strings.TrimRight(p, ".")
		if p == "" {
			continue
		}
		if len(p) == 8 && allDigits(p) && len(out) > 0 {
			continue
		}
		if n := len(out); n > 0 && allDigits(p) && allDigits(lastSegment(out[n-1])) {
			out[n-1] += "." + p
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, "-")
}

// lastSegment is the text after the final dot, so "5.5" reads as digits.
func lastSegment(s string) string {
	if i := strings.LastIndex(s, "."); i >= 0 {
		return s[i+1:]
	}
	return s
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isDigit(s[i]) {
			return false
		}
	}
	return true
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// Family is the vendor prefix before the first dash of the Canonical id:
// claude, gpt, gemini, grok, ... A provider or gateway path and a ":variant"
// suffix are dropped first, so "anthropic/claude-opus-5-5" and
// "openai-codex/gpt-6.1-sol:high" read as claude and gpt, like their bare
// spellings. A bare CLI alias reads as the family it resolves to ("opus" →
// claude, "flash" → gemini; see cliAliasFamilies), so independence checks
// and review-model exclusion see an aliased author as its real family.
// Canonical is unchanged: per-model statistics keep the alias as its own id.
// Unknown stays Unknown. An agy Orchestrator id is Unknown too (see
// isOrchestrator): its planner and executor are not in the id.
func Family(model string) string {
	m := Canonical(model)
	if m == Unknown || isOrchestrator(m) {
		return Unknown
	}
	if f, ok := cliAliasFamily(model); ok {
		return f
	}
	if i := strings.Index(m, "-"); i >= 0 {
		return m[:i]
	}
	return m
}

// isOrchestrator reports whether a canonical id is an agy Orchestrator id
// ("gemini-pro-orchestrator", "gemini-pro-orchestrator-neon", ...). One
// Orchestrator run uses a planner and an executor chosen in agy's saved
// settings, which can be Claude models, so the "gemini" prefix does not name
// the run's family. Until the pair is recorded the family is Unknown, which
// keeps review-independence checks from treating the run as gemini-only.
// IsOrchestrator reports whether model names an agy Orchestrator id, in any
// spelling Canonical accepts. The attribution resolver uses it to decide when
// to record the run's planner and executor (hivecommons/hive#23583).
func IsOrchestrator(model string) bool {
	return isOrchestrator(Canonical(model))
}

func isOrchestrator(canonical string) bool {
	return strings.HasPrefix(canonical, "gemini-") && strings.Contains(canonical, "-orchestrator")
}

// Bucket folds a model's family into the fixed set the accuracy card shows:
// the named vendors keep their family, everything else known is BucketOther,
// and an unknown model stays Unknown so an agent without a recorded model is
// never mistaken for a person.
func Bucket(model string) string {
	switch f := Family(model); f {
	case Unknown:
		return Unknown
	case BucketClaude, BucketGPT, BucketGemini:
		return f
	default:
		return BucketOther
	}
}

// SameFamily reports whether both models are known and share a family. The
// second result is false when either side is Unknown, so callers can tell
// "cross-family" from "cannot say".
func SameFamily(a, b string) (same, known bool) {
	fa, fb := Family(a), Family(b)
	if fa == Unknown || fb == Unknown {
		return false, false
	}
	return fa == fb, true
}

// RunFamilies is the set of vendor families one run used: a single model
// contributes its own family, and an agy Orchestrator run contributes the
// families of its recorded planner and executor (hivecommons/hive#23577).
// It returns nil when the run's family cannot be known: an unknown model,
// or an Orchestrator run whose planner or executor is unknown (including
// no recorded pair at all, which is how a pre-recording trailer reads).
// A mixed pair (Claude planner, Gemini executor) returns both families.
func RunFamilies(model, planner, executor string) []string {
	if !IsOrchestrator(model) {
		if f := Family(model); f != Unknown {
			return []string{f}
		}
		return nil
	}
	pf, ef := Family(planner), Family(executor)
	if pf == Unknown || ef == Unknown {
		return nil
	}
	if pf == ef {
		return []string{pf}
	}
	return []string{pf, ef}
}

// RunFamily is the one family a run belongs to when plural families would
// be guessing: the sole entry of RunFamilies, or Unknown when the run used
// several families or its families are not known.
func RunFamily(model, planner, executor string) string {
	if fams := RunFamilies(model, planner, executor); len(fams) == 1 {
		return fams[0]
	}
	return Unknown
}

// SameFamilyRun reports whether the run (model plus, for an Orchestrator
// id, its recorded planner and executor) and other share a family. The
// second result is false when either side's family is not known, so an
// Orchestrator run with an unknown pair is "cannot say", never gemini-only,
// while a recorded Claude planner makes a Claude reviewer same-family and
// a pair of two Gemini models makes a Gemini reviewer same-family.
func SameFamilyRun(model, planner, executor, other string) (same, known bool) {
	fams := RunFamilies(model, planner, executor)
	of := Family(other)
	if len(fams) == 0 || of == Unknown {
		return false, false
	}
	for _, f := range fams {
		if f == of {
			return true, true
		}
	}
	return false, true
}
