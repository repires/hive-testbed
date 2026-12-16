package config

import (
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Accepted-model notice (hivecommons/hive#24110).
//
// A hive with a Model Filter admits only the models on its allowlist, but a
// contributor used to learn that only when the relay was refused — the raw
// patterns are not names anyone can set, and none of the surfaces said how to
// ask for another model. The fields below turn that policy into a notice with
// readable names, the effort floor and a request link.

const (
	// DefaultContributeModelRequestURL is where the notice sends a contributor
	// who wants another model when the owner has set no link: a new issue on
	// this hive's primary repository.
	DefaultContributeModelRequestURL = "https://github.com/hivecommons/hive/issues/new?labels=enhancement"

	// contributeModelDisplayNamesMax is the cap on stored display names (each
	// bounded to contributeModelDisplayNameMaxRunes), so a pasted wall of text
	// cannot become the notice every contributor reads.
	contributeModelDisplayNamesMax      = 32
	contributeModelDisplayNameMaxRunes  = 64
	contributeModelDisplayNamesMaxRunes = 512
	contributeModelRequestURLMaxRunes   = 512
)

// AcceptedModelsEnforced reports whether this hive actually refuses models off
// the allowlist: rejection on AND a non-empty allowlist. With either missing
// every model is accepted, so no surface may claim otherwise.
func (h *HubConfig) AcceptedModelsEnforced() bool {
	if h == nil {
		return false
	}
	return h.ContributeRejectUnknownModels && len(h.ContributeAllowModels) > 0
}

// AcceptedModelNames is the readable accepted-model list a contributor sees:
// the owner's display names, or the allowlist patterns themselves when no
// display name is set (the historical behaviour, and the only honest fallback
// — a pattern is at least the thing the filter matches).
func (h *HubConfig) AcceptedModelNames() []string {
	if h == nil {
		return nil
	}
	if names := SplitContributeModelDisplayNames(h.ContributeModelDisplayNames); len(names) > 0 {
		return names
	}
	return append([]string(nil), h.ContributeAllowModels...)
}

// ModelRequestURL is where a contributor asks this hive for another model:
// the owner's link, or the primary repository's new-issue form when unset.
func (h *HubConfig) ModelRequestURL() string {
	if h == nil {
		return DefaultContributeModelRequestURL
	}
	if u := strings.TrimSpace(h.ContributeModelRequestURL); u != "" {
		return u
	}
	return DefaultContributeModelRequestURL
}

// NormalizeContributeModelDisplayNames splits the stored comma/newline
// separated display list, dropping blanks and duplicates while keeping order,
// and re-serializes it. An empty or whitespace-only list stores as "" so the
// pattern fallback in AcceptedModelNames stays in force.
func NormalizeContributeModelDisplayNames(raw string) string {
	names := SplitContributeModelDisplayNames(raw)
	if len(names) == 0 {
		return ""
	}
	return strings.Join(names, ", ")
}

// ValidateContributeModelDisplayNames is the governor-hub write gate for the
// display list: bounded size, bounded count, no control characters.
func ValidateContributeModelDisplayNames(raw string) (string, error) {
	if utf8.RuneCountInString(raw) > contributeModelDisplayNamesMaxRunes {
		return "", fmt.Errorf("model display names must be at most %d characters", contributeModelDisplayNamesMaxRunes)
	}
	names := SplitContributeModelDisplayNames(raw)
	if len(names) > contributeModelDisplayNamesMax {
		return "", fmt.Errorf("at most %d model display names", contributeModelDisplayNamesMax)
	}
	for _, name := range names {
		if utf8.RuneCountInString(name) > contributeModelDisplayNameMaxRunes {
			return "", fmt.Errorf("model display name %q is too long", name)
		}
	}
	return NormalizeContributeModelDisplayNames(raw), nil
}

// ValidateContributeModelRequestURL is the governor-hub write gate for the
// request link: an absolute http(s) URL, or empty for the default. Anything
// else is refused rather than published on a contributor-facing notice.
func ValidateContributeModelRequestURL(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	if utf8.RuneCountInString(v) > contributeModelRequestURLMaxRunes {
		return "", fmt.Errorf("model request URL must be at most %d characters", contributeModelRequestURLMaxRunes)
	}
	u, err := url.Parse(v)
	if err != nil || !u.IsAbs() || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("model request URL must be an absolute http(s) URL")
	}
	return v, nil
}

// SplitContributeModelDisplayNames splits a comma- or newline-separated display
// list into clean names, preserving order and dropping blanks and duplicates.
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
