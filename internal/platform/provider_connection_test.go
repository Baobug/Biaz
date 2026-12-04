package platform

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProviderConnectionTestUsesSavedKeyWithoutPersistingDraftOrSendingItElsewhere(t *testing.T) {
	var hits atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer synthetic-connection-key" {
			t.Error("wrong endpoint or credential")
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "fixture" || body["max_tokens"] != float64(32) {
			t.Error(body)
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": "OK"}}}})
	}))
	defer origin.Close()
	var stolen atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { stolen.Store(true) }))
	defer other.Close()
	s := testStore(t)
	_, err := s.SaveRuntime("providers", RuntimeInput{RuntimeItem: RuntimeItem{ID: "connection", Name: "Connection", Enabled: true, BaseURL: origin.URL + "/v1", APIFormat: "chat_completions", Model: "saved-model"}, Token: "synthetic-connection-key"})
	if err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, s)
	request := func(base string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]any{"provider_id": "connection", "base_url": base, "api_format": "chat_completions", "model": "fixture"})
		return call(h, "POST", "/api/runtime/providers/test", string(raw))
	}
	response := request(origin.URL + "/v1")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"ok":true`) || strings.Contains(response.Body.String(), "synthetic-connection-key") {
		t.Fatal(response.Code, response.Body.String())
	}
	response = request(other.URL)
	if response.Code != 400 || stolen.Load() {
		t.Fatal("saved key sent to another endpoint", response.Code)
	}
	config, _ := s.RuntimeConfig()
	if len(config["providers"]) != 1 || config["providers"][0].Model != "saved-model" || hits.Load() != 1 {
		t.Fatal("test changed persistent configuration", config)
	}
}

func TestProviderConnectionTestKeepsAuthenticationFailureSpecificAndKeyRedacted(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"error":{"code":"invalid_api_key","message":"synthetic-private-key"}}`))
	}))
	defer origin.Close()
	s := testStore(t)
	h := testHandler(t, s)
	raw, _ := json.Marshal(map[string]any{"base_url": origin.URL, "api_format": "chat_completions", "model": "fixture", "token": "synthetic-private-key"})
	response := call(h, "POST", "/api/runtime/providers/test", string(raw))
	if response.Code != 502 || !strings.Contains(response.Body.String(), `"http_status":401`) || strings.Contains(response.Body.String(), "synthetic-private-key") {
		t.Fatal(response.Code, response.Body.String())
	}
	config, _ := s.RuntimeConfig()
	if len(config["providers"]) != 0 {
		t.Fatal("connection test saved a draft")
	}
}

func TestSavedProviderAndTwoProjectTasksSurviveReopen(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	_, err := s.SaveRuntime("providers", RuntimeInput{RuntimeItem: RuntimeItem{ID: "persist", Name: "Persistence", Enabled: true, BaseURL: "https://provider.example.test/v1", APIFormat: "chat_completions", Model: "fixture"}, Token: "synthetic-persistence-key"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if _, err = s.CreateTaskWithOptions(p.ID, name, "backend", "https://api.baiz.test/read", "只读", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "persist"}}); err != nil {
			t.Fatal(err)
		}
	}
	root := s.Root
	s.Close()
	reopened, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	config, err := reopened.RuntimeConfig()
	if err != nil || len(config["providers"]) != 1 || !config["providers"][0].CredentialConfigured {
		t.Fatal(config, err)
	}
	state, err := reopened.StateFor(p.ID, "")
	if err != nil || len(state.Tasks) != 2 || len(state.TaskCatalog) != 2 || state.Tasks[0].ID == state.Tasks[1].ID {
		t.Fatal(state, err)
	}
}

func TestProviderConnectionTestAcceptsReasoningOnlyBudgetLimit(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "length", "message": map[string]any{"content": "", "reasoning_content": "thinking fixture"}}}, "usage": map[string]any{"prompt_tokens": 15, "completion_tokens": 32}})
	}))
	defer origin.Close()
	s := testStore(t)
	raw, _ := json.Marshal(map[string]any{"base_url": origin.URL, "api_format": "chat_completions", "model": "fixture", "token": "synthetic-key"})
	response := call(testHandler(t, s), "POST", "/api/runtime/providers/test", string(raw))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"ok":true`) || !strings.Contains(response.Body.String(), `"output_limited":true`) {
		t.Fatal(response.Code, response.Body.String())
	}
}
