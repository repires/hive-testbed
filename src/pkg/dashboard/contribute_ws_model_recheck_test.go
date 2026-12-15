package dashboard

import (
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hivecommons/hive/pkg/config"
)

// TestModelRecheckOnReady tests that a relay that connected on an accepted model
// and later reports an unlisted model on ready gets task_unavailable instead of
// being assigned work. The relay is NOT disconnected.
func TestModelRecheckOnReady_UnlistedModelGetsNoWork(t *testing.T) {
	s, ts := setupWSTest(t)
	t.Cleanup(ts.Close)
	s.deps = &Dependencies{Config: &config.Config{}}
	s.deps.Config.Hub.ContributeAllowModels = []string{"anthropic/*"}
	s.deps.Config.Hub.ContributeRejectUnknownModels = true

	const user = "recheck-user"
	token, _ := registerWSUser(t, s, user)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	readMsg(t, conn) // challenge
	if err := conn.WriteJSON(WSMessage{Type: "auth_response", RegistrationToken: token, CLIBackend: "omp", Model: "anthropic/claude-opus-5-5"}); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	auth := readUntil(t, conn, "auth_ok", "auth_failed")
	if auth.Type != "auth_ok" {
		t.Fatalf("expected auth_ok, got %s: %s", auth.Type, auth.Reason)
	}

	// First ready with accepted model - should get work (or task_unavailable for other reasons)
	got := readyWithModel(t, conn, "anthropic/claude-opus-5-5")
	if got.Type == "auth_failed" {
		t.Fatalf("accepted model should not be refused on ready, got %s: %s", got.Type, got.Reason)
	}

	// Second ready with unlisted model - should get task_unavailable with model_not_accepted
	got = readyWithModel(t, conn, "openai/gpt-4o")
	if got.Type != "task_unavailable" || got.Reason != taskUnavailableModelNotAccepted {
		t.Fatalf("unlisted model on ready must get task_unavailable/model_not_accepted, got %s %q", got.Type, got.Reason)
	}
	if len(got.AcceptedModels) != 1 || got.AcceptedModels[0] != "anthropic/*" {
		t.Errorf("task_unavailable should list accepted models, got %v", got.AcceptedModels)
	}
	if !strings.Contains(got.Message, "openai/gpt-4o") {
		t.Errorf("task_unavailable message should mention rejected model, got %q", got.Message)
	}

	// Connection should still be open - send another ready with accepted model
	got = readyWithModel(t, conn, "anthropic/claude-opus-5-5")
	if got.Type == "auth_failed" {
		t.Fatalf("connection should not be closed; accepted model should work again, got auth_failed")
	}
}

// TestModelRecheckOnReady_AcceptedModelAgainGetsWork tests that after a rejected
// model, reporting an accepted model again allows work to be assigned.
func TestModelRecheckOnReady_AcceptedModelAgainGetsWork(t *testing.T) {
	s, ts := setupWSTest(t)
	t.Cleanup(ts.Close)
	s.deps = &Dependencies{Config: &config.Config{}}
	s.deps.Config.Hub.ContributeAllowModels = []string{"anthropic/*"}
	s.deps.Config.Hub.ContributeRejectUnknownModels = true

	const user = "recheck-user-2"
	token, _ := registerWSUser(t, s, user)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	readMsg(t, conn)
	if err := conn.WriteJSON(WSMessage{Type: "auth_response", RegistrationToken: token, CLIBackend: "omp", Model: "anthropic/claude-opus-5-5"}); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	auth := readUntil(t, conn, "auth_ok", "auth_failed")
	if auth.Type != "auth_ok" {
		t.Fatalf("expected auth_ok, got %s", auth.Type)
	}

	// First ready: accepted model
	got := readyWithModel(t, conn, "anthropic/claude-opus-5-5")
	if got.Type == "auth_failed" {
		t.Fatalf("accepted model refused: %s", got.Reason)
	}

	// Second ready: unlisted model
	got = readyWithModel(t, conn, "openai/gpt-4o")
	if got.Type != "task_unavailable" || got.Reason != taskUnavailableModelNotAccepted {
		t.Fatalf("expected task_unavailable/model_not_accepted, got %s %q", got.Type, got.Reason)
	}

	// Third ready: accepted model again - should not be refused
	got = readyWithModel(t, conn, "anthropic/claude-sonnet-5-5")
	if got.Type == "auth_failed" {
		t.Fatalf("connection closed after rejected model; should still accept accepted model")
	}
	if got.Type == "task_unavailable" && got.Reason == taskUnavailableModelNotAccepted {
		t.Fatalf("accepted model after rejection should not get model_not_accepted")
	}
}

// TestModelRecheckOnReady_RotationAcceptedUnlisted tests that when a relay
// alternates between accepted and unlisted models, every task runs on an
// accepted model.
func TestModelRecheckOnReady_RotationAcceptedUnlisted(t *testing.T) {
	s, ts := setupWSTest(t)
	t.Cleanup(ts.Close)
	s.deps = &Dependencies{Config: &config.Config{}}
	s.deps.Config.Hub.ContributeAllowModels = []string{"anthropic/*"}
	s.deps.Config.Hub.ContributeRejectUnknownModels = true

	const user = "recheck-user-3"
	token, _ := registerWSUser(t, s, user)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	readMsg(t, conn)
	if err := conn.WriteJSON(WSMessage{Type: "auth_response", RegistrationToken: token, CLIBackend: "omp", Model: "anthropic/claude-opus-5-5"}); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	auth := readUntil(t, conn, "auth_ok", "auth_failed")
	if auth.Type != "auth_ok" {
		t.Fatalf("expected auth_ok, got %s", auth.Type)
	}

	models := []string{
		"anthropic/claude-opus-5-5", // accepted
		"openai/gpt-4o",             // unlisted
		"anthropic/claude-sonnet-5-5", // accepted
		"google/gemini-2-pro",       // unlisted
		"anthropic/claude-haiku-5-5",  // accepted
	}

	for i, m := range models {
		got := readyWithModel(t, conn, m)
		if strings.HasPrefix(m, "anthropic/") {
			if got.Type == "auth_failed" {
				t.Fatalf("iteration %d: accepted model %q got auth_failed", i, m)
			}
			if got.Type == "task_unavailable" && got.Reason == taskUnavailableModelNotAccepted {
				t.Fatalf("iteration %d: accepted model %q got model_not_accepted", i, m)
			}
		} else {
			if got.Type != "task_unavailable" || got.Reason != taskUnavailableModelNotAccepted {
				t.Fatalf("iteration %d: unlisted model %q should get task_unavailable/model_not_accepted, got %s %q", i, m, got.Type, got.Reason)
			}
		}
	}
}

// TestModelRecheckOnReady_ModelOnReadyIsModelTaskRunsOn tests that the model
// reported on ready is the model the task runs on (i.e., the connection's
// model is updated).
func TestModelRecheckOnReady_ModelOnReadyIsModelTaskRunsOn(t *testing.T) {
	s, ts := setupWSTest(t)
	t.Cleanup(ts.Close)
	s.deps = &Dependencies{Config: &config.Config{}}
	s.deps.Config.Hub.ContributeAllowModels = []string{"anthropic/*"}
	s.deps.Config.Hub.ContributeRejectUnknownModels = true

	const user = "recheck-user-4"
	token, _ := registerWSUser(t, s, user)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	readMsg(t, conn)
	if err := conn.WriteJSON(WSMessage{Type: "auth_response", RegistrationToken: token, CLIBackend: "omp", Model: "anthropic/claude-opus-5-5"}); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	auth := readUntil(t, conn, "auth_ok", "auth_failed")
	if auth.Type != "auth_ok" {
		t.Fatalf("expected auth_ok, got %s", auth.Type)
	}

	// Send ready with sonnet model
	got := readyWithModel(t, conn, "anthropic/claude-sonnet-5-5")
	if got.Type == "auth_failed" {
		t.Fatalf("accepted model refused: %s", got.Reason)
	}

	// Verify the connection's model was updated
	s.contributeHub.mu.RLock()
	for _, c := range s.contributeHub.connections {
		if c.profile != nil && c.profile.GitHubUsername == user {
			if c.model != "anthropic/claude-sonnet-5-5" {
				t.Errorf("connection model not updated to sonnet, got %q", c.model)
			}
			if c.profile.Model != "anthropic/claude-sonnet-5-5" {
				t.Errorf("profile model not updated to sonnet, got %q", c.profile.Model)
			}
			break
		}
	}
	s.contributeHub.mu.RUnlock()
}

// TestModelRecheckOnReady_ModelExceptionWorks tests that a model exception
// allows a relay to switch to a model that would otherwise be rejected.
func TestModelRecheckOnReady_ModelExceptionWorks(t *testing.T) {
	s, ts := setupWSTest(t)
	t.Cleanup(ts.Close)
	s.deps = &Dependencies{Config: &config.Config{}}
	s.deps.Config.Hub.ContributeAllowModels = []string{"anthropic/*"}
	s.deps.Config.Hub.ContributeRejectUnknownModels = true

	const user = "recheck-user-5"
	token, id := registerWSUser(t, s, user)

	// Grant exception for openai/gpt-4o
	p := findContributor(id)
	p.ModelException = &ContributorModelException{
		Models:     []string{"openai/gpt-4o"},
		ExpiresAt:  time.Now().Add(time.Hour),
	}
	if err := saveContributorProfile(p); err != nil {
		t.Fatalf("save exception: %v", err)
	}

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	readMsg(t, conn)
	if err := conn.WriteJSON(WSMessage{Type: "auth_response", RegistrationToken: token, CLIBackend: "omp", Model: "anthropic/claude-opus-5-5"}); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	auth := readUntil(t, conn, "auth_ok", "auth_failed")
	if auth.Type != "auth_ok" {
		t.Fatalf("expected auth_ok, got %s", auth.Type)
	}

	// Ready with exception model - should be accepted
	got := readyWithModel(t, conn, "openai/gpt-4o")
	if got.Type == "auth_failed" {
		t.Fatalf("exception model refused on ready: %s", got.Reason)
	}
	if got.Type == "task_unavailable" && got.Reason == taskUnavailableModelNotAccepted {
		t.Fatalf("exception model got model_not_accepted: %+v", got)
	}

	// Verify connection model updated to exception model
	s.contributeHub.mu.RLock()
	for _, c := range s.contributeHub.connections {
		if c.profile != nil && c.profile.GitHubUsername == user {
			if c.model != "openai/gpt-4o" {
				t.Errorf("connection model not updated to exception model, got %q", c.model)
			}
			break
		}
	}
	s.contributeHub.mu.RUnlock()
}

// TestModelRecheckOnReady_RejectUnknownOffNoChange tests that when
// contribute_reject_unknown_models is off, the model re-check does not
// change behavior - any model is accepted.
func TestModelRecheckOnReady_RejectUnknownOffNoChange(t *testing.T) {
	s, ts := setupWSTest(t)
	t.Cleanup(ts.Close)
	s.deps = &Dependencies{Config: &config.Config{}}
	s.deps.Config.Hub.ContributeAllowModels = []string{"anthropic/*"}
	s.deps.Config.Hub.ContributeRejectUnknownModels = false // OFF

	const user = "recheck-user-6"
	token, _ := registerWSUser(t, s, user)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	readMsg(t, conn)
	if err := conn.WriteJSON(WSMessage{Type: "auth_response", RegistrationToken: token, CLIBackend: "omp", Model: "anthropic/claude-opus-5-5"}); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	auth := readUntil(t, conn, "auth_ok", "auth_failed")
	if auth.Type != "auth_ok" {
		t.Fatalf("expected auth_ok, got %s", auth.Type)
	}

	// With reject_unknown=false, any model should be accepted
	models := []string{
		"anthropic/claude-opus-5-5",
		"openai/gpt-4o",
		"google/gemini-2-pro",
		"unknown-model",
	}

	for _, m := range models {
		got := readyWithModel(t, conn, m)
		if got.Type == "auth_failed" {
			t.Fatalf("model %q should not be refused with reject_unknown=false: %s", m, got.Reason)
		}
		if got.Type == "task_unavailable" && got.Reason == taskUnavailableModelNotAccepted {
			t.Fatalf("model %q should not get model_not_accepted with reject_unknown=false", m)
		}
	}
}

// readyWithModel sends a ready message with the given model and returns the
// first task_unavailable, task_assign, or auth_failed response.
func readyWithModel(t *testing.T, conn *websocket.Conn, model string) WSMessage {
	t.Helper()
	if err := conn.WriteJSON(WSMessage{Type: "ready", Model: model, ModelSource: modelSourceConfigured}); err != nil {
		t.Fatalf("write ready: %v", err)
	}
	return readUntil(t, conn, "task_unavailable", "task_assign", "auth_failed")
}
