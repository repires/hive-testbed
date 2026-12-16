package dashboard

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hivecommons/hive/pkg/config"
)

func modelCheckServer(t *testing.T, configure func(*config.HubConfig)) *Server {
	t.Helper()
	s := NewServer(0, slog.Default())
	s.deps = &Dependencies{Config: &config.Config{}}
	s.deps.Config.Hub.ContributeAllowModels = []string{"claude-opus*", "claude-sonnet*"}
	s.deps.Config.Hub.ContributeRejectUnknownModels = true
	if configure != nil {
		configure(&s.deps.Config.Hub)
	}
	s.contributeHub = &ContributeWSHub{server: s}
	return s
}

func modelCheck(t *testing.T, s *Server, query string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/contribute/model-check?"+query, nil)
	rec := httptest.NewRecorder()
	s.handleContributeModelCheck(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v (%s)", err, rec.Body.String())
	}
	return resp
}

func TestModelCheckAcceptedModel(t *testing.T) {
	s := modelCheckServer(t, nil)
	resp := modelCheck(t, s, "model=claude-opus-5&backend=claudecode&effort=high")
	if resp["accepted"] != true || resp["reason"] != "" {
		t.Fatalf("expected accepted, got %v", resp)
	}
}

func TestModelCheckRefusedNamedModel(t *testing.T) {
	s := modelCheckServer(t, func(h *config.HubConfig) {
		h.ContributeModelDisplayNames = "Claude Opus 5, Claude Sonnet 5"
	})
	resp := modelCheck(t, s, "model=gpt-6.1-terra&backend=codex&effort=high")
	if resp["accepted"] != false || resp["reason"] != "model_not_accepted" {
		t.Fatalf("expected model_not_accepted, got %v", resp)
	}
	names, _ := resp["accepted_model_names"].([]any)
	if len(names) != 2 || names[0] != "Claude Opus 5" {
		t.Fatalf("expected display names, got %v", resp["accepted_model_names"])
	}
	if resp["model_request_url"] != config.DefaultContributeModelRequestURL {
		t.Fatalf("expected default request URL, got %v", resp["model_request_url"])
	}
}

func TestModelCheckEmptyModelRejected(t *testing.T) {
	s := modelCheckServer(t, nil)
	resp := modelCheck(t, s, "backend=claudecode&effort=high")
	if resp["accepted"] != false || resp["reason"] != "model_not_reported" {
		t.Fatalf("expected model_not_reported, got %v", resp)
	}
}

func TestModelCheckEffortBelowFloor(t *testing.T) {
	s := modelCheckServer(t, func(h *config.HubConfig) {
		h.ContributeAllowModels = []string{"*"}
		h.ContributeRejectUnknownModels = false
		h.ContributeMinReasoningEffort = "medium"
	})
	resp := modelCheck(t, s, "model=some-model&backend=claudecode&effort=low")
	if resp["accepted"] != false || resp["reason"] != "effort_below_minimum" {
		t.Fatalf("expected effort_below_minimum, got %v", resp)
	}
	if resp["min_reasoning_effort"] != "medium" {
		t.Fatalf("expected floor medium, got %v", resp["min_reasoning_effort"])
	}
}
