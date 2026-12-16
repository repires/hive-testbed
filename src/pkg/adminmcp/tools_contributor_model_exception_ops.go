package adminmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hivecommons/hive/pkg/config"
)

// contribute.model_exception grants, lists, and removes per-contributor model
// exceptions through the owner-only PUT/DELETE
// /api/contributors/{id}/model-exception endpoints. The exception lets one
// contributor use models the hive-wide Model Filter refuses, and optionally a
// lower effort floor, so the hive can test a model before deciding to allow it
// for everyone. It widens model and effort admission only; trust tier, rate
// limits and review rules are untouched. It is never included in the public
// fleet response.
const (
	WriteOpContributeModelException = "contribute.model_exception"
)

type contributeModelExceptionOp struct{}

func contributeModelExceptionWriteOps() []WriteOp { return []WriteOp{contributeModelExceptionOp{}} }

type contributeModelExceptionAction string

const (
	contributeModelExceptionActionGrant  contributeModelExceptionAction = "grant"
	contributeModelExceptionActionRemove contributeModelExceptionAction = "remove"
)

var contributeModelExceptionActions = []contributeModelExceptionAction{
	contributeModelExceptionActionGrant,
	contributeModelExceptionActionRemove,
}

func contributeModelExceptionActionArg() string {
	names := make([]string, len(contributeModelExceptionActions))
	for i, a := range contributeModelExceptionActions {
		names[i] = string(a)
	}
	return strings.Join(names, ", ")
}

type contributeModelExceptionArgs struct {
	ContributorID    string   `json:"contributor_id"`
	Action           string   `json:"action"`
	Models           []string `json:"models,omitempty"`
	MinReasoningEffort string  `json:"min_reasoning_effort,omitempty"`
	ExpiresInDays    *int     `json:"expires_in_days,omitempty"`
	NoExpiry         bool     `json:"no_expiry,omitempty"`
	Note             string   `json:"note,omitempty"`
}

func (contributeModelExceptionOp) Name() string { return WriteOpContributeModelException }

func (contributeModelExceptionOp) Description() string {
	return fmt.Sprintf("Grant or remove a per-contributor model exception through PUT/DELETE %s, the owner-only endpoints the dashboard uses. Pass contributor_id and action (%s). For grant, also pass models (patterns, same matching as the Model Filter) and/or min_reasoning_effort (ladder level or \"none\" for no floor), optional expires_in_days (1-365, default 14) or no_expiry (true for no expiry, deliberate opt-in), and optional note (max 500 chars). For remove, only contributor_id and action=remove are required. The preview shows the contributor's current exception (if any) and the requested change. write_confirm refuses if the contributor's exception changed after the preview. Owner only.", contributeModelExceptionPath, contributeModelExceptionActionArg())
}

const contributeModelExceptionPath = "/api/contributors/{id}/model-exception"

func (contributeModelExceptionOp) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"contributor_id": map[string]any{
				"type":        "string",
				"description": "The contributor's ID (e.g., \"c-alice\").",
			},
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"grant", "remove"},
				"description": "Action to perform: grant or remove.",
			},
			"models": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Model patterns for the exception (same matching as Model Filter). Required for grant.",
			},
			"min_reasoning_effort": map[string]any{
				"type":        "string",
				"description": "Lower effort floor for the contributor: a ladder level or \"none\" to lift the floor entirely. Optional for grant.",
			},
			"expires_in_days": map[string]any{
				"type":        "integer",
				"minimum":     1,
				"maximum":     365,
				"description": "Expiry in days (1-365, default 14). Ignored if no_expiry is true. Optional for grant.",
			},
			"no_expiry": map[string]any{
				"type":        "boolean",
				"description": "Grant with no expiry (deliberate opt-in). Optional for grant.",
			},
			"note": map[string]any{
				"type":        "string",
				"description": "Optional note explaining the exception (max 500 chars). Optional for grant.",
			},
		},
		"required":            []string{"contributor_id", "action"},
		"additionalProperties": false,
	}
}

func parseContributeModelExceptionArgs(args map[string]any) (contributeModelExceptionArgs, error) {
	var a contributeModelExceptionArgs
	if err := mapToStruct(args, &a); err != nil {
		return a, err
	}
	a.ContributorID = strings.TrimSpace(a.ContributorID)
	a.Action = strings.ToLower(strings.TrimSpace(a.Action))
	a.MinReasoningEffort = strings.ToLower(strings.TrimSpace(a.MinReasoningEffort))
	a.Note = strings.TrimSpace(a.Note)
	if a.ContributorID == "" {
		return a, fmt.Errorf("%s: contributor_id is required", WriteOpContributeModelException)
	}
	validAction := false
	for _, act := range contributeModelExceptionActions {
		if a.Action == string(act) {
			validAction = true
			break
		}
	}
	if !validAction {
		return a, fmt.Errorf("%s: action must be one of %s", WriteOpContributeModelException, contributeModelExceptionActionArg())
	}
	if a.Action == string(contributeModelExceptionActionGrant) {
		if len(a.Models) == 0 && a.MinReasoningEffort == "" {
			return a, fmt.Errorf("%s: grant requires at least one model pattern or min_reasoning_effort", WriteOpContributeModelException)
		}
		for _, m := range a.Models {
			m = strings.TrimSpace(m)
			if m == "" {
				continue
			}
			if strings.Trim(m, "*") == "" {
				return a, fmt.Errorf("%s: model pattern must name a model, not match every model", WriteOpContributeModelException)
			}
		}
		if a.MinReasoningEffort != "" && a.MinReasoningEffort != "none" {
			var err error
			if a.MinReasoningEffort, err = config.NormalizeContributeMinReasoningEffort(a.MinReasoningEffort); err != nil {
				return a, err
			}
		}
		if a.ExpiresInDays != nil {
			if *a.ExpiresInDays < 1 || *a.ExpiresInDays > 365 {
				return a, fmt.Errorf("%s: expires_in_days must be between 1 and 365 (or set no_expiry)", WriteOpContributeModelException)
			}
		}
		if len(a.Note) > 500 {
			a.Note = a.Note[:500]
		}
	}
	return a, nil
}

type contributeModelExceptionState struct {
	ContributorID    string   `json:"contributor_id"`
	GitHubUsername   string   `json:"github_username"`
	TrustTier        string   `json:"trust_tier"`
	Models           []string `json:"models,omitempty"`
	MinReasoningEffort string  `json:"min_reasoning_effort,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	Note             string   `json:"note,omitempty"`
	GrantedBy        string   `json:"granted_by,omitempty"`
	GrantedAt        *time.Time `json:"granted_at,omitempty"`
}

func contributeModelExceptionRead(ctx context.Context, provider Provider, contributorID string) (contributeModelExceptionState, error) {
	data, err := provider.Read(ctx, ToolContributorsList, map[string]any{})
	if err != nil {
		return contributeModelExceptionState{}, fmt.Errorf("read contributors: %w", err)
	}
	contributors, ok := data.(map[string]any)["contributors"].([]any)
	if !ok {
		return contributeModelExceptionState{}, fmt.Errorf("unexpected contributors response")
	}
	for _, c := range contributors {
		prof, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if prof["contributor_id"] == contributorID {
			st := contributeModelExceptionState{
				ContributorID:  contributorID,
				GitHubUsername: getString(prof, "github_username"),
				TrustTier:      getString(prof, "trust_tier"),
			}
			if ex, ok := prof["model_exception"].(map[string]any); ok && ex != nil {
				st.Models = getStringSlice(ex, "models")
				st.MinReasoningEffort = getString(ex, "min_reasoning_effort")
				if expStr := getString(ex, "expires_at"); expStr != "" {
					if t, err := time.Parse(time.RFC3339, expStr); err == nil {
						st.ExpiresAt = &t
					}
				}
				st.Note = getString(ex, "note")
				st.GrantedBy = getString(ex, "granted_by")
				if grantStr := getString(ex, "granted_at"); grantStr != "" {
					if t, err := time.Parse(time.RFC3339, grantStr); err == nil {
						st.GrantedAt = &t
					}
				}
			}
			return st, nil
		}
	}
	return contributeModelExceptionState{}, fmt.Errorf("contributor %s not found", contributorID)
}

func (contributeModelExceptionOp) Preview(ctx context.Context, args map[string]any) (WritePreview, error) {
	parsed, err := parseContributeModelExceptionArgs(args)
	if err != nil {
		return WritePreview{}, err
	}
	contributorPath := strings.Replace(contributeModelExceptionPath, "{id}", parsed.ContributorID, 1)
	if parsed.Action == string(contributeModelExceptionActionRemove) {
		return WritePreview{
			Operation:           WriteOpContributeModelException,
			Summary:             fmt.Sprintf("Remove model exception for contributor %s", parsed.ContributorID),
			Target:              contributorPath,
			Request:             WriteRequest{Method: http.MethodDelete, Path: contributorPath},
			Effects:             []string{fmt.Sprintf("Removes model exception for contributor %s", parsed.ContributorID)},
			WideningDisclosure:  "",
			ConfirmationMessage: fmt.Sprintf("Remove model exception for contributor %s?", parsed.ContributorID),
		}, nil
	}
	// grant
	var modelsDesc string
	if len(parsed.Models) > 0 {
		modelsDesc = fmt.Sprintf("models: %s", strings.Join(parsed.Models, ", "))
	}
	var effortDesc string
	if parsed.MinReasoningEffort != "" {
		effortDesc = fmt.Sprintf("effort floor: %s", parsed.MinReasoningEffort)
	}
	var expiryDesc string
	if parsed.NoExpiry {
		expiryDesc = "no expiry"
	} else {
		days := defaultModelExceptionDays
		if parsed.ExpiresInDays != nil {
			days = *parsed.ExpiresInDays
		}
		expiryDesc = fmt.Sprintf("expires in %d day(s)", days)
	}
	var noteDesc string
	if parsed.Note != "" {
		noteDesc = fmt.Sprintf("note: %s", parsed.Note)
	}
	parts := []string{}
	if modelsDesc != "" { parts = append(parts, modelsDesc) }
	if effortDesc != "" { parts = append(parts, effortDesc) }
	parts = append(parts, expiryDesc)
	if noteDesc != "" { parts = append(parts, noteDesc) }
	return WritePreview{
		Operation:           WriteOpContributeModelException,
		Summary:             fmt.Sprintf("Grant model exception for contributor %s: %s", parsed.ContributorID, strings.Join(parts, "; ")),
		Target:              contributorPath,
		Request:             WriteRequest{Method: http.MethodPut, Path: contributorPath, Body: args},
		Effects:             []string{fmt.Sprintf("Grants model exception to contributor %s", parsed.ContributorID)},
		WideningDisclosure:  "This widens model and/or effort admission for one contributor only. The hive-wide filter still applies to everyone else.",
		ConfirmationMessage: fmt.Sprintf("Grant model exception to contributor %s with %s?", parsed.ContributorID, strings.Join(parts, ", ")),
		Details: map[string]any{
			"contributor_id":       parsed.ContributorID,
			"models":               parsed.Models,
			"min_reasoning_effort": parsed.MinReasoningEffort,
			"expires_in_days":      parsed.ExpiresInDays,
			"no_expiry":            parsed.NoExpiry,
			"note":                 parsed.Note,
		},
	}, nil
}

func (contributeModelExceptionOp) PreviewWithProvider(ctx context.Context, args map[string]any, provider Provider) (WritePreview, error) {
	parsed, err := parseContributeModelExceptionArgs(args)
	if err != nil {
		return WritePreview{}, err
	}
	st, err := contributeModelExceptionRead(ctx, provider, parsed.ContributorID)
	if err != nil {
		return WritePreview{}, err
	}
	preview, err := (contributeModelExceptionOp{}).Preview(ctx, args)
	if err != nil {
		return WritePreview{}, err
	}
	// Add current state to details
	if preview.Details == nil {
		preview.Details = map[string]any{}
	}
	preview.Details["current_exception"] = map[string]any{
		"models":               st.Models,
		"min_reasoning_effort": st.MinReasoningEffort,
		"expires_at":           st.ExpiresAt,
		"note":                 st.Note,
		"granted_by":           st.GrantedBy,
		"granted_at":           st.GrantedAt,
	}
	if st.Models != nil || st.MinReasoningEffort != "" {
		preview.Summary = fmt.Sprintf("Change model exception for contributor %s (current: models=%v effort=%s): %s", parsed.ContributorID, st.Models, st.MinReasoningEffort, preview.Summary)
	}
	// Compute fingerprint for confirm guard
	fpData := map[string]any{
		"models":               st.Models,
		"min_reasoning_effort": st.MinReasoningEffort,
		"expires_at":           st.ExpiresAt,
		"note":                 st.Note,
	}
	fpBytes, _ := json.Marshal(fpData)
	preview.StateFingerprint = fmt.Sprintf("%x", fpBytes)
	return preview, nil
}

func (contributeModelExceptionOp) ConfirmGuard(ctx context.Context, args map[string]any, provider Provider) (string, error) {
	parsed, err := parseContributeModelExceptionArgs(args)
	if err != nil {
		return "", err
	}
	st, err := contributeModelExceptionRead(ctx, provider, parsed.ContributorID)
	if err != nil {
		return "", err
	}
	// Fingerprint the current exception state
	fpData := map[string]any{
		"models":               st.Models,
		"min_reasoning_effort": st.MinReasoningEffort,
		"expires_at":           st.ExpiresAt,
		"note":                 st.Note,
	}
	fpBytes, _ := json.Marshal(fpData)
	return fmt.Sprintf("%x", fpBytes), nil
}

func (contributeModelExceptionOp) ConfirmResult(ctx context.Context, args map[string]any, provider Provider) (any, error) {
	parsed, err := parseContributeModelExceptionArgs(args)
	if err != nil {
		return nil, err
	}
	st, err := contributeModelExceptionRead(ctx, provider, parsed.ContributorID)
	if err != nil {
		return nil, err
	}
	result := map[string]any{
		"contributor_id":       st.ContributorID,
		"github_username":      st.GitHubUsername,
		"models":               st.Models,
		"min_reasoning_effort": st.MinReasoningEffort,
		"note":                 st.Note,
		"granted_by":           st.GrantedBy,
	}
	if st.ExpiresAt != nil {
		result["expires_at"] = st.ExpiresAt
	}
	if st.GrantedAt != nil {
		result["granted_at"] = st.GrantedAt
	}
	return result, nil
}

func getString(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func getStringSlice(m map[string]any, key string) []string {
	if v, ok := m[key].([]any); ok {
		out := make([]string, len(v))
		for i, s := range v {
			if str, ok := s.(string); ok {
				out[i] = str
			}
		}
		return out
	}
	return nil
}

func mapToStruct(m map[string]any, out any) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// defaultModelExceptionDays mirrors pkg/dashboard's default.
const defaultModelExceptionDays = 14
