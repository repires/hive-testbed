package dashboard

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/hivecommons/hive/pkg/config"
)

// #24110 accepted-models notice: the contributor page must show the models this
// hive accepts (readable names, not raw patterns) with the effort floor and a
// request line, and the surfaces that print the list (relay output, status
// payload, policy card) must agree with the live config. Written FAILING first:
// none of this existed before the implementation.

// noticeHubConfig is a hive with the Model Filter enforced, an effort floor
// and readable display names — the configuration the notice exists for.
func noticeHubConfig() config.HubConfig {
	return config.HubConfig{
		ContributeAllowModels:         []string{"claude-opus*", "claude-sonnet*"},
		ContributeRejectUnknownModels: true,
		ContributeModelDisplayNames:   "Claude Opus 4.5, Claude Sonnet 4.5",
		ContributeMinReasoningEffort:  "low",
	}
}

// renderContributePageWithHub is renderContributePage with the hub section of
// the config the page reads before rendering.
func renderContributePageWithHub(t *testing.T, hub config.HubConfig) string {
	t.Helper()
	setupContributeEnv(t)
	s := NewServer(0, slog.Default())
	if s.deps == nil {
		s.deps = &Dependencies{Config: &config.Config{}, Logger: slog.Default()}
	}
	s.deps.Config.Hub = hub
	s.registerContributeRoutes()
	req := httptest.NewRequest(http.MethodGet, "/contribute", nil)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestContributePageRendersAcceptedModelsNotice(t *testing.T) {
	body := renderContributePageWithHub(t, noticeHubConfig())
	for _, want := range []string{
		`id="onboarding-accepted-models"`, // Onboarding notice, above the setup commands
		`class="cc-accepted-models"`,      // ops policy card uses the same class
		".cc-accepted-models{",            // its styles
		"function ccAcceptedModelsHTML(",  // ONE renderer for both surfaces
		"function renderAcceptedModelsPolicy(",
		"renderAcceptedModelsPolicy(d.accepted_models_policy", // hydrated from /api/contribute/status
		"safeRender('accepted-models'",                        // and refreshed by opsPoll
		"Models this hive accepts:",                           // the sentence a contributor reads
		"Want to use a different model?",                      // the request line
	} {
		if !strings.Contains(body, want) {
			t.Errorf("rendered page missing accepted-models notice marker %q", want)
		}
	}
	// The notice must not be baked into the page: it is painted from the policy
	// payload, so a hive that changes its filter changes the notice with no
	// redeploy. No display name may appear in the served markup.
	if strings.Contains(body, "Claude Opus 4.5") {
		t.Error("page must render accepted model names from the live payload, not the template")
	}
}

func TestAcceptedModelsPolicyPublishedOnlyWhenEnforced(t *testing.T) {
	srv := newMinimalServer(t)
	hub := srv.deps.Config.Hub
	hub.ContributeAllowModels = []string{"claude-opus*", "claude-sonnet*"}
	hub.ContributeRejectUnknownModels = true
	hub.ContributeModelRequestURL = "https://example.com/request-model"
	hub.ContributeMinReasoningEffort = "low"
	srv.deps.Config.Hub = hub

	p := srv.buildContributeAdmissionPolicy()
	if len(p.AcceptedModelNames) != 2 || p.AcceptedModelNames[0] != "claude-opus*" {
		t.Errorf("display names should fall back to the patterns, got %v", p.AcceptedModelNames)
	}
	if p.ModelRequestURL != "https://example.com/request-model" {
		t.Errorf("request URL = %q", p.ModelRequestURL)
	}
	if p.MinReasoningEffort != "low" {
		t.Errorf("effort floor = %q", p.MinReasoningEffort)
	}

	// Display names replace the patterns as soon as they are set, normalized.
	hub.ContributeModelDisplayNames = " Claude Opus 4.5 , ,Claude Sonnet 4.5 ,Claude Opus 4.5"
	srv.deps.Config.Hub = hub
	p = srv.buildContributeAdmissionPolicy()
	want := []string{"Claude Opus 4.5", "Claude Sonnet 4.5"}
	if len(p.AcceptedModelNames) != len(want) || p.AcceptedModelNames[0] != want[0] || p.AcceptedModelNames[1] != want[1] {
		t.Errorf("accepted model names = %v, want %v", p.AcceptedModelNames, want)
	}

	// Rejection off, or an empty allowlist: EVERY model is accepted, so no
	// surface may name any (the raw patterns stay the only machine-readable
	// list, for other consumers).
	for _, tc := range []struct {
		name   string
		reject bool
		models []string
	}{
		{"rejection off", false, []string{"claude-opus*"}},
		{"empty allowlist", true, nil},
	} {
		hub.ContributeRejectUnknownModels = tc.reject
		hub.ContributeAllowModels = tc.models
		srv.deps.Config.Hub = hub
		p = srv.buildContributeAdmissionPolicy()
		if p.AcceptedModelNames != nil || p.ModelRequestURL != "" {
			t.Errorf("%s: policy must not publish accepted names, got (%v,%q)", tc.name, p.AcceptedModelNames, p.ModelRequestURL)
		}
		if p.MinReasoningEffort != "low" {
			t.Errorf("%s: effort floor must still be published, got %q", tc.name, p.MinReasoningEffort)
		}
	}
}

func TestContributeStatusPublishesAcceptedModelsPolicy(t *testing.T) {
	srv := newMinimalServer(t)
	srv.deps.Config.Hub = noticeHubConfig()
	req := httptest.NewRequest("GET", "/api/contribute/status", nil)
	w := httptest.NewRecorder()
	srv.handleContributeStatus(w, req)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Policy map[string]any `json:"accepted_models_policy"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Policy == nil {
		t.Fatalf("status payload has no accepted_models_policy: %s", w.Body.String())
	}
	for key, want := range map[string]any{
		"accepted_model_names":  nil, // checked for content below
		"min_reasoning_effort":  "low",
		"model_request_url":     config.DefaultContributeModelRequestURL,
		"reject_unknown_models": true,
	} {
		if want == nil {
			continue
		}
		if body.Policy[key] != want {
			t.Errorf("accepted_models_policy[%q] = %v, want %v", key, body.Policy[key], want)
		}
	}
	names, _ := body.Policy["accepted_model_names"].([]any)
	if len(names) != 2 || names[0] != "Claude Opus 4.5" {
		t.Errorf("accepted_models_policy accepted names = %v, want the display names", body.Policy["accepted_model_names"])
	}
}

func TestGovernorHubAcceptedModelNotice(t *testing.T) {
	srv := newFullServer(t)
	put := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("PUT", "/api/governor/hub", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		markOwnerRequest(req)
		srv.handleGovernorHub(w, req)
		return w
	}
	getHub := func() map[string]any {
		req := httptest.NewRequest("GET", "/api/config/governor", nil)
		markOwnerRequest(req)
		w := httptest.NewRecorder()
		srv.handleGovernorConfigGet(w, req)
		if w.Code != 200 {
			t.Fatalf("config GET %d: %s", w.Code, w.Body.String())
		}
		var body struct {
			Hub map[string]any `json:"hub"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return body.Hub
	}

	// An unset request URL surfaces RESOLVED, like the cooldown period: the
	// owner sees the link a contributor actually gets.
	if h := getHub(); h["contribute_model_request_url"] != config.DefaultContributeModelRequestURL ||
		h["contribute_model_display_names"] != "" {
		t.Errorf("defaults = (%v,%v)", h["contribute_model_display_names"], h["contribute_model_request_url"])
	}

	if w := put(`{"contribute_model_display_names":"  Claude Opus 4.5 , ,Claude Opus 4.5 ","contribute_model_request_url":"https://example.com/ask"}`); w.Code != 200 {
		t.Fatalf("PUT names/url: %d %s", w.Code, w.Body.String())
	}
	if got := srv.deps.Config.Hub.ContributeModelDisplayNames; got != "Claude Opus 4.5" {
		t.Errorf("stored display names = %q, want the deduped single name", got)
	}
	if got := srv.deps.Config.Hub.ContributeModelRequestURL; got != "https://example.com/ask" {
		t.Errorf("stored request url = %q", got)
	}

	// The request link is printed on a contributor-facing notice, so a value
	// that is not an absolute http(s) URL is refused rather than published.
	for _, bad := range []string{`"ftp://example.com"`, `"not-a-url"`, `"javascript:alert(1)"`} {
		if w := put(`{"contribute_model_request_url":` + bad + `}`); w.Code != http.StatusBadRequest {
			t.Errorf("request_url %s should 400, got %d", bad, w.Code)
		}
	}
	if got := srv.deps.Config.Hub.ContributeModelRequestURL; got != "https://example.com/ask" {
		t.Errorf("rejected PUT must not change request url, got %q", got)
	}

	// A PUT that names neither key leaves both alone — this handler is one
	// big PATCH-like PUT used by single-toggle callers.
	if w := put(`{"contribute_reject_unknown_models":true}`); w.Code != 200 {
		t.Fatalf("toggle PUT: %d %s", w.Code, w.Body.String())
	}
	if got := srv.deps.Config.Hub.ContributeModelDisplayNames; got != "Claude Opus 4.5" {
		t.Errorf("unrelated PUT cleared display names: %q", got)
	}
	if got := srv.deps.Config.Hub.ContributeModelRequestURL; got != "https://example.com/ask" {
		t.Errorf("unrelated PUT cleared request url: %q", got)
	}

	// An explicit empty value clears, which restores the documented defaults
	// (patterns instead of names, the primary-repo issue form).
	if w := put(`{"contribute_model_display_names":"","contribute_model_request_url":""}`); w.Code != 200 {
		t.Fatalf("clear PUT: %d %s", w.Code, w.Body.String())
	}
	h := getHub()
	if h["contribute_model_display_names"] != "" || h["contribute_model_request_url"] != config.DefaultContributeModelRequestURL {
		t.Errorf("after clearing, GET = (%v,%v)", h["contribute_model_display_names"], h["contribute_model_request_url"])
	}
}

// The refusal a relay receives carries the readable names and the request line
// beside the raw patterns, so the relay never has to show a pattern as if it
// were a model name.
func dialModelAuth(t *testing.T, hub config.HubConfig, msg WSMessage) WSMessage {
	t.Helper()
	s, ts := setupWSTest(t)
	t.Cleanup(ts.Close)
	s.deps = &Dependencies{Config: &config.Config{}}
	s.deps.Config.Hub = hub
	token, _ := registerWSUser(t, s, "accepted-models-user")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	readMsg(t, conn) // challenge
	msg.Type = "auth_response"
	msg.RegistrationToken = token
	if err := conn.WriteJSON(msg); err != nil {
		t.Fatalf("write: %v", err)
	}
	return readMsg(t, conn)
}

func TestWSAuthFailedCarriesAcceptedModelNotice(t *testing.T) {
	hub := noticeHubConfig()
	hub.ContributeModelRequestURL = "https://example.com/request-model"
	got := dialModelAuth(t, hub, WSMessage{CLIBackend: "claude", Model: "gpt-4o"})
	if got.Type != "auth_failed" {
		t.Fatalf("expected auth_failed, got %s (%q)", got.Type, got.Reason)
	}
	// The existing raw-pattern contract stays intact.
	if len(got.AcceptedModels) != 2 || got.AcceptedModels[0] != "claude-opus*" {
		t.Errorf("raw accepted models = %v", got.AcceptedModels)
	}
	if len(got.AcceptedModelNames) != 2 || got.AcceptedModelNames[0] != "Claude Opus 4.5" {
		t.Errorf("readable accepted model names = %v", got.AcceptedModelNames)
	}
	if got.ModelRequestURL != "https://example.com/request-model" {
		t.Errorf("model request url = %q", got.ModelRequestURL)
	}

	// No display names configured: the relay falls back to the patterns, not to
	// an empty list.
	hub.ContributeModelDisplayNames = ""
	got = dialModelAuth(t, hub, WSMessage{CLIBackend: "claude", Model: "gpt-4o"})
	if got.Type != "auth_failed" || len(got.AcceptedModelNames) != 2 || got.AcceptedModelNames[0] != "claude-opus*" {
		t.Errorf("fallback notice = %s %v", got.Type, got.AcceptedModelNames)
	}

	// A hive that enforces nothing must not claim a model filter.
	hub.ContributeRejectUnknownModels = false
	got = dialModelAuth(t, hub, WSMessage{CLIBackend: "claude", Model: "gpt-4o"})
	if got.Type != "auth_ok" {
		t.Fatalf("unenforced filter should admit, got %s", got.Type)
	}
	if got.AcceptedModelNames != nil || got.ModelRequestURL != "" {
		t.Errorf("auth_ok must not carry a notice, got (%v,%q)", got.AcceptedModelNames, got.ModelRequestURL)
	}
}

// The pending-relay refusal (a relay that connected before it knew its model,
// then named one off the list) prints the same notice.
func TestModelPendingRefusalCarriesAcceptedModelNotice(t *testing.T) {
	s, ts := setupWSTest(t)
	t.Cleanup(ts.Close)
	s.deps = &Dependencies{Config: &config.Config{}}
	s.deps.Config.Hub = noticeHubConfig()
	token, _ := registerWSUser(t, s, "pending-notice-user")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	readMsg(t, conn) // challenge
	// Authenticates with NO model: admitted pending under #24113, not refused.
	if err := conn.WriteJSON(WSMessage{Type: "auth_response", RegistrationToken: token, CLIBackend: "claude"}); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	if first := readUntil(t, conn, "auth_ok", "auth_failed"); first.Type != "auth_ok" {
		t.Fatalf("expected auth_ok (pending admission), got %s: %q", first.Type, first.Reason)
	}
	if err := conn.WriteJSON(WSMessage{Type: "ready", Model: "gpt-4o", ModelSource: modelSourceConfigured}); err != nil {
		t.Fatalf("write ready: %v", err)
	}
	got := readUntil(t, conn, "task_unavailable", "task_assign", "auth_failed")
	if got.Type != "auth_failed" {
		t.Fatalf("expected auth_failed for the unlisted model, got %s", got.Type)
	}
	if len(got.AcceptedModelNames) != 2 || got.AcceptedModelNames[0] != "Claude Opus 4.5" {
		t.Errorf("readable names = %v", got.AcceptedModelNames)
	}
	if got.ModelRequestURL != config.DefaultContributeModelRequestURL {
		t.Errorf("request url = %q", got.ModelRequestURL)
	}
}
