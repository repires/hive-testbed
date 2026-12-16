package config

import "strings"

// Accepted-model notice for contributor preflight (#9, hivecommons/hive#24110).
// Trimmed port of PR #48 helpers: read-only notice derivation only. The
// governor write-gate validators stay with that PR if it lands separately.
const DefaultContributeModelRequestURL = "https://github.com/hivecommons/hive/issues/new?labels=enhancement"

// AcceptedModelsEnforced reports whether this hive refuses models off the
// allowlist: reject-unknown on AND a non-empty allowlist.
func (h *HubConfig) AcceptedModelsEnforced() bool {
	if h == nil {
		return false
	}
	return h.ContributeRejectUnknownModels && len(h.ContributeAllowModels) > 0
}

// AcceptedModelNames is the readable accepted-model list: owner display
// names, or the allowlist patterns themselves when unset.
func (h *HubConfig) AcceptedModelNames() []string {
	if h == nil {
		return nil
	}
	if names := SplitContributeModelDisplayNames(h.ContributeModelDisplayNames); len(names) > 0 {
		return names
	}
	return append([]string(nil), h.ContributeAllowModels...)
}

// ModelRequestURL is where a contributor asks for another model.
func (h *HubConfig) ModelRequestURL() string {
	if h == nil {
		return DefaultContributeModelRequestURL
	}
	if u := strings.TrimSpace(h.ContributeModelRequestURL); u != "" {
		return u
	}
	return DefaultContributeModelRequestURL
}

// SplitContributeModelDisplayNames splits a comma/newline list into clean
// names, preserving order, dropping blanks and duplicates.
func SplitContributeModelDisplayNames(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	seen := make(map[string]bool, 4)
	for _, name := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }) {
		name = strings.Join(strings.Fields(name), " ")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}
