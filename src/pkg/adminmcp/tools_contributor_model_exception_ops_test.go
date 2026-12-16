package adminmcp

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// contributorModelExceptionProvider serves contributors_list reads and applies
// writes to the contributor profiles map.
type contributorModelExceptionProvider struct {
	profiles map[string]map[string]any
	requests []WriteRequest
}

func newContributorModelExceptionProvider() *contributorModelExceptionProvider {
	now := time.Now().UTC()
	modelAny := []any{"gpt-x*"}
	return &contributorModelExceptionProvider{
		profiles: map[string]map[string]any{
			"c-alice": {
				"contributor_id": "c-alice",
				"github_username": "alice",
				"trust_tier": "contributor",
				"model_exception": map[string]any{
					"models":               modelAny,
					"min_reasoning_effort": "low",
					"expires_at":           now.Add(14 * 24 * time.Hour).Format(time.RFC3339),
					"note":                 "testing gpt-x",
					"granted_by":           "owner",
					"granted_at":           now.Format(time.RFC3339),
				},
			},
			"c-bob": {
				"contributor_id": "c-bob",
				"github_username": "bob",
				"trust_tier": "contributor",
			},
		},
	}
}

func (p *contributorModelExceptionProvider) Read(_ context.Context, tool string, args map[string]any) (any, error) {
	if tool != ToolContributorsList {
		return map[string]any{}, nil
	}
	profiles := make([]any, 0, len(p.profiles))
	for _, prof := range p.profiles {
		profCopy := map[string]any{}
		for k, v := range prof {
			profCopy[k] = v
		}
		profiles = append(profiles, profCopy)
	}
	return map[string]any{"contributors": profiles}, nil
}

func (p *contributorModelExceptionProvider) ExecuteWrite(_ context.Context, req WriteRequest) (any, error) {
	p.requests = append(p.requests, req)
	// Extract contributor_id from path: /api/contributors/{id}/model-exception
	path := req.Path
	if !strings.HasPrefix(path, "/api/contributors/") {
		return nil, fmt.Errorf("unexpected path: %s", path)
	}
	parts := strings.Split(path, "/")
	if len(parts) < 4 {
		return nil, fmt.Errorf("unexpected path: %s", path)
	}
	contributorID := parts[3]

	prof, ok := p.profiles[contributorID]
	if !ok {
		return nil, fmt.Errorf("contributor not found: %s", contributorID)
	}

	if req.Method == http.MethodDelete {
		delete(prof, "model_exception")
		return map[string]any{"ok": true}, nil
	}

	if req.Method == http.MethodPut {
		body := req.Body.(map[string]any)
		var models []string
		if m, ok := body["models"].([]string); ok {
			models = m
		}
		effort := ""
		if e, ok := body["min_reasoning_effort"].(string); ok {
			effort = e
		}
		var expiresAtStr string
		if !getBool(body, "no_expiry") {
			days := defaultModelExceptionDays
			if d, ok := body["expires_in_days"].(float64); ok {
				days = int(d)
			}
			t := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour)
			expiresAtStr = t.Format(time.RFC3339)
		}
		note := ""
		if n, ok := body["note"].(string); ok {
			note = n
		}
		// Store as JSON-compatible types (what the real API returns)
		modelAny := make([]any, len(models))
		for i, m := range models {
			modelAny[i] = m
		}
		prof["model_exception"] = map[string]any{
			"models":               modelAny,
			"min_reasoning_effort": effort,
			"expires_at":           expiresAtStr,
			"note":                 note,
			"granted_by":           "owner",
			"granted_at":           time.Now().UTC().Format(time.RFC3339),
		}
		return map[string]any{"ok": true, "model_exception": prof["model_exception"]}, nil
	}

	return nil, fmt.Errorf("unexpected method: %s", req.Method)
}

func getBool(m map[string]any, key string) bool {
	if v, ok := m[key].(bool); ok {
		return v
	}
	return false
}

func contributorModelExceptionHandler(p *contributorModelExceptionProvider) *Handler {
	return NewHandler(p, WithWritesEnabled(true), WithPendingStore(NewMemoryPendingStore()), WithHiveID("hive-a"))
}

func contributorModelExceptionPreview(t *testing.T, h *Handler, args map[string]any) (WritePreview, string) {
	t.Helper()
	out, err := h.PreviewWrite(context.Background(), map[string]any{"operation": WriteOpContributeModelException, "args": args})
	if err != nil {
		t.Fatalf("preview %v: %v", args, err)
	}
	m := out.(map[string]any)
	return m["preview"].(WritePreview), m["confirmation_id"].(string)
}

func TestContributorModelExceptionGrant(t *testing.T) {
	p := newContributorModelExceptionProvider()
	h := contributorModelExceptionHandler(p)

	// Grant exception to bob (who has none)
	preview, id := contributorModelExceptionPreview(t, h, map[string]any{
		"contributor_id":       "c-bob",
		"action":               "grant",
		"models":               []string{"gpt-y*"},
		"min_reasoning_effort": "medium",
		"expires_in_days":      7,
		"note":                 "test gpt-y",
	})
	if preview.Request.Method != http.MethodPut {
		t.Fatalf("method = %s, want PUT", preview.Request.Method)
	}
	if !strings.Contains(preview.Request.Path, "/api/contributors/c-bob/model-exception") {
		t.Fatalf("path = %s", preview.Request.Path)
	}
	if !strings.Contains(preview.Summary, "c-bob") || !strings.Contains(preview.Summary, "gpt-y*") {
		t.Fatalf("summary = %s", preview.Summary)
	}
	if preview.WideningDisclosure == "" {
		t.Fatal("widening disclosure empty")
	}
	if preview.Details == nil || preview.Details["contributor_id"] != "c-bob" {
		t.Fatalf("details = %v", preview.Details)
	}

	// Confirm
	result, err := h.ConfirmWrite(context.Background(), map[string]any{"confirmation_id": id})
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	m := result.(map[string]any)
	if m["operation"] != WriteOpContributeModelException {
		t.Fatalf("operation = %v", m["operation"])
	}
	if len(p.requests) != 1 {
		t.Fatalf("requests = %d", len(p.requests))
	}
	req := p.requests[0]
	if req.Method != http.MethodPut {
		t.Fatalf("req method = %s", req.Method)
	}
	body := req.Body.(map[string]any)
	if body["models"] != nil && len(body["models"].([]string)) != 1 {
		t.Fatalf("body models = %v", body["models"])
	}
	if body["min_reasoning_effort"] != "medium" {
		t.Fatalf("body effort = %v", body["min_reasoning_effort"])
	}

	// ConfirmResult reads back
	if m["after"] == nil {
		t.Fatal("after is nil")
	}
	after := m["after"].(map[string]any)
	if after["contributor_id"] != "c-bob" {
		t.Fatalf("after contributor_id = %v", after["contributor_id"])
	}
	if after["models"] == nil || len(after["models"].([]string)) != 1 {
		t.Fatalf("after models = %v", after["models"])
	}
}

func TestContributorModelExceptionGrantNoExpiry(t *testing.T) {
	p := newContributorModelExceptionProvider()
	h := contributorModelExceptionHandler(p)

	preview, id := contributorModelExceptionPreview(t, h, map[string]any{
		"contributor_id":  "c-bob",
		"action":          "grant",
		"models":          []string{"gpt-z*"},
		"no_expiry":       true,
		"note":            "permanent test",
	})
	if preview.Summary == "" {
		t.Fatal("summary empty")
	}
	if !strings.Contains(preview.Summary, "no expiry") {
		t.Fatalf("summary lacks no expiry: %s", preview.Summary)
	}

	result, err := h.ConfirmWrite(context.Background(), map[string]any{"confirmation_id": id})
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	m := result.(map[string]any)
	if m["after"] == nil {
		t.Fatal("after is nil")
	}
	after := m["after"].(map[string]any)
	if after["expires_at"] != nil {
		t.Fatalf("after expires_at should be nil for no_expiry: %v", after["expires_at"])
	}
}

func TestContributorModelExceptionRemove(t *testing.T) {
	p := newContributorModelExceptionProvider()
	h := contributorModelExceptionHandler(p)

	// Remove alice's exception
	preview, id := contributorModelExceptionPreview(t, h, map[string]any{
		"contributor_id": "c-alice",
		"action":         "remove",
	})
	if preview.Request.Method != http.MethodDelete {
		t.Fatalf("method = %s, want DELETE", preview.Request.Method)
	}
	if !strings.Contains(preview.Request.Path, "/api/contributors/c-alice/model-exception") {
		t.Fatalf("path = %s", preview.Request.Path)
	}
	if !strings.Contains(preview.Summary, "c-alice") {
		t.Fatalf("summary = %s", preview.Summary)
	}

	result, err := h.ConfirmWrite(context.Background(), map[string]any{"confirmation_id": id})
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	m := result.(map[string]any)
	if len(p.requests) != 1 {
		t.Fatalf("requests = %d", len(p.requests))
	}
	req := p.requests[0]
	if req.Method != http.MethodDelete {
		t.Fatalf("req method = %s", req.Method)
	}
	// ConfirmResult should show no exception
	if m["after"] == nil {
		t.Fatal("after is nil")
	}
	after := m["after"].(map[string]any)
	if after["models"] != nil && len(after["models"].([]string)) > 0 {
		t.Fatalf("after models should be empty: %v", after["models"])
	}
}

func TestContributorModelExceptionRefusesBadArgs(t *testing.T) {
	p := newContributorModelExceptionProvider()
	h := contributorModelExceptionHandler(p)

	// Missing contributor_id
	_, err := h.PreviewWrite(context.Background(), map[string]any{"operation": WriteOpContributeModelException, "args": map[string]any{
		"action": "grant",
		"models": []string{"gpt-*"},
	}})
	if err == nil {
		t.Fatal("expected error for missing contributor_id")
	}

	// Missing action
	_, err = h.PreviewWrite(context.Background(), map[string]any{"operation": WriteOpContributeModelException, "args": map[string]any{
		"contributor_id": "c-bob",
	}})
	if err == nil {
		t.Fatal("expected error for missing action")
	}

	// Invalid action
	_, err = h.PreviewWrite(context.Background(), map[string]any{"operation": WriteOpContributeModelException, "args": map[string]any{
		"contributor_id": "c-bob",
		"action":         "invalid",
	}})
	if err == nil {
		t.Fatal("expected error for invalid action")
	}

	// Grant without models or effort
	_, err = h.PreviewWrite(context.Background(), map[string]any{"operation": WriteOpContributeModelException, "args": map[string]any{
		"contributor_id": "c-bob",
		"action":         "grant",
	}})
	if err == nil {
		t.Fatal("expected error for grant without models or effort")
	}

	// Wildcard model pattern
	_, err = h.PreviewWrite(context.Background(), map[string]any{"operation": WriteOpContributeModelException, "args": map[string]any{
		"contributor_id": "c-bob",
		"action":         "grant",
		"models":         []string{"*"},
	}})
	if err == nil {
		t.Fatal("expected error for wildcard model pattern")
	}

	// Invalid expires_in_days
	_, err = h.PreviewWrite(context.Background(), map[string]any{"operation": WriteOpContributeModelException, "args": map[string]any{
		"contributor_id":  "c-bob",
		"action":          "grant",
		"models":          []string{"gpt-*"},
		"expires_in_days": 400,
	}})
	if err == nil {
		t.Fatal("expected error for expires_in_days > 365")
	}

	// Invalid min_reasoning_effort
	_, err = h.PreviewWrite(context.Background(), map[string]any{"operation": WriteOpContributeModelException, "args": map[string]any{
		"contributor_id":       "c-bob",
		"action":               "grant",
		"min_reasoning_effort": "invalid",
	}})
	if err == nil {
		t.Fatal("expected error for invalid min_reasoning_effort")
	}
}

func TestContributorModelExceptionStaleConfirm(t *testing.T) {
	p := newContributorModelExceptionProvider()
	h := contributorModelExceptionHandler(p)

	// Preview grant
	_, id := contributorModelExceptionPreview(t, h, map[string]any{
		"contributor_id": "c-bob",
		"action":         "grant",
		"models":         []string{"gpt-y*"},
	})

	// Modify the exception directly (simulating another caller changing it)
	p.profiles["c-bob"]["model_exception"] = map[string]any{
		"models":               []string{"other-*"},
		"min_reasoning_effort": "high",
		"expires_at":           time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339),
		"note":                 "changed by another",
		"granted_by":           "owner",
		"granted_at":           time.Now().UTC().Format(time.RFC3339),
	}

	// Confirm should fail with stale error
	_, err := h.ConfirmWrite(context.Background(), map[string]any{"confirmation_id": id})
	if err == nil {
		t.Fatal("expected stale confirmation error")
	}
	if !strings.Contains(err.Error(), "stale") {
		t.Fatalf("expected stale error, got: %v", err)
	}
}

func TestContributorModelExceptionNotFound(t *testing.T) {
	p := newContributorModelExceptionProvider()
	h := contributorModelExceptionHandler(p)

	_, err := h.PreviewWrite(context.Background(), map[string]any{"operation": WriteOpContributeModelException, "args": map[string]any{
		"contributor_id": "c-nonexistent",
		"action":         "grant",
		"models":         []string{"gpt-*"},
	}})
	if err == nil {
		t.Fatal("expected error for nonexistent contributor")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not found error, got: %v", err)
	}
}

func TestContributorModelExceptionPreviewShowsCurrent(t *testing.T) {
	p := newContributorModelExceptionProvider()
	h := contributorModelExceptionHandler(p)

	// Preview grant for alice who already has an exception
	preview, _ := contributorModelExceptionPreview(t, h, map[string]any{
		"contributor_id": "c-alice",
		"action":         "grant",
		"models":         []string{"new-*"},
	})
	if preview.Details == nil || preview.Details["current_exception"] == nil {
		t.Fatal("current_exception missing from details")
	}
	current := preview.Details["current_exception"].(map[string]any)
	if current["models"] == nil || len(current["models"].([]string)) == 0 {
		t.Fatal("current models should show gpt-x*")
	}
	if current["min_reasoning_effort"] != "low" {
		t.Fatalf("current effort should be low: %v", current["min_reasoning_effort"])
	}
}

func TestContributorModelExceptionConfirmResultReadsBack(t *testing.T) {
	p := newContributorModelExceptionProvider()
	h := contributorModelExceptionHandler(p)

	_, id := contributorModelExceptionPreview(t, h, map[string]any{
		"contributor_id": "c-bob",
		"action":         "grant",
		"models":         []string{"gpt-y*"},
		"note":           "test note",
	})

	result, err := h.ConfirmWrite(context.Background(), map[string]any{"confirmation_id": id})
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	m := result.(map[string]any)
	after := m["after"].(map[string]any)
	if after["note"] != "test note" {
		t.Fatalf("after note = %v", after["note"])
	}
	if after["models"] == nil || len(after["models"].([]string)) != 1 {
		t.Fatalf("after models = %v", after["models"])
	}
	if after["granted_by"] != "owner" {
		t.Fatalf("granted_by = %v", after["granted_by"])
	}
}

func TestContributorModelExceptionRemoveNonExistentException(t *testing.T) {
	p := newContributorModelExceptionProvider()
	h := contributorModelExceptionHandler(p)

	// Remove bob's exception (he doesn't have one)
	preview, id := contributorModelExceptionPreview(t, h, map[string]any{
		"contributor_id": "c-bob",
		"action":         "remove",
	})
	if !strings.Contains(preview.Summary, "c-bob") {
		t.Fatalf("summary = %s", preview.Summary)
	}

	result, err := h.ConfirmWrite(context.Background(), map[string]any{"confirmation_id": id})
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	m := result.(map[string]any)
	if len(p.requests) != 1 {
		t.Fatalf("requests = %d", len(p.requests))
	}
	req := p.requests[0]
	if req.Method != http.MethodDelete {
		t.Fatalf("req method = %s", req.Method)
	}
	// ConfirmResult should show no exception
	after := m["after"].(map[string]any)
	if after["models"] != nil && len(after["models"].([]string)) > 0 {
		t.Fatalf("after models should be empty: %v", after["models"])
	}
}
