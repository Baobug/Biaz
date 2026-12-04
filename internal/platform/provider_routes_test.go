package platform

import (
	"baiz/internal/modelapi"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFeaturedProviderTemplatesAreOrderedAndDoNotCreateSavedProviders(t *testing.T) {
	s := testStore(t)
	h := testHandler(t, s)
	response := call(h, "GET", "/api/runtime/provider-presets", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body)
	}
	var out struct {
		Presets []providerPreset `json:"presets"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	want := []string{"glm", "deepseek", "openai", "xai", "qwen"}
	if len(out.Presets) < len(want) {
		t.Fatal("priority templates missing")
	}
	for i, id := range want {
		p := out.Presets[i]
		if p.ID != id || !p.Featured || p.ShortName == "" || p.AuthMode != "bearer" || !modelapi.ValidFormat(p.APIFormat) || !strings.HasPrefix(p.BaseURL, "https://") || !strings.HasPrefix(p.DocsURL, "https://") {
			t.Fatalf("template %d: %+v", i, p)
		}
	}
	if out.Presets[1].BaseURL != "https://api.deepseek.com" || out.Presets[2].APIFormat != modelapi.Responses {
		t.Fatal("default connection parameters changed")
	}
	config, err := s.RuntimeConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(config["providers"]) != 0 {
		t.Fatal("viewing templates created configured providers")
	}
}

func TestCodingAndKimiTemplatesKeepBillingEndpointsSeparate(t *testing.T) {
	s := testStore(t)
	h := testHandler(t, s)
	w := call(h, "GET", "/api/runtime/provider-presets", "")
	var out struct {
		Presets []providerPreset `json:"presets"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	byID := map[string]providerPreset{}
	for _, p := range out.Presets {
		if _, exists := byID[p.ID]; exists {
			t.Fatal("duplicate template", p.ID)
		}
		byID[p.ID] = p
	}
	for _, want := range []struct{ id, url, protocol, billing string }{
		{"glm-coding-plan", "https://open.bigmodel.cn/api/coding/paas/v4", modelapi.Chat, "subscription"},
		{"qwen-coding-plan", "https://coding.dashscope.aliyuncs.com/v1", modelapi.Chat, "subscription"},
		{"kimi", "https://api.moonshot.cn/v1", modelapi.Chat, "usage"},
		{"kimi-code", "https://api.kimi.com/coding/v1", modelapi.Responses, "subscription"},
	} {
		p := byID[want.id]
		if p.BaseURL != want.url || p.APIFormat != want.protocol || p.BillingMode != want.billing || p.AuthMode != "bearer" || !p.Featured || p.Note == "" || p.DocsURL == "" {
			t.Fatal("incorrect template", want.id, p)
		}
	}
	if byID["glm"].BaseURL == byID["glm-coding-plan"].BaseURL || byID["qwen"].BaseURL == byID["qwen-coding-plan"].BaseURL || byID["kimi"].BaseURL == byID["kimi-code"].BaseURL {
		t.Fatal("billing endpoint mixed")
	}
}

func TestProviderModelDiscoveryDoesNotLeakSavedKeyToChangedAddress(t *testing.T) {
	var hit atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit.Add(1)
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer synthetic-stored-key" {
			t.Error("wrong endpoint or key")
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "synthetic-model"}}})
	}))
	defer origin.Close()
	var stolen atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { stolen.Store(true) }))
	defer other.Close()
	s := testStore(t)
	input := RuntimeInput{RuntimeItem: RuntimeItem{ID: "test", Name: "Test", Enabled: true, BaseURL: origin.URL + "/v1", APIFormat: "responses", Model: "test"}, Token: "synthetic-stored-key"}
	if _, e := s.SaveRuntime("providers", input); e != nil {
		t.Fatal(e)
	}
	h, e := NewHandler(s, t.TempDir(), "127.0.0.1:39190")
	if e != nil {
		t.Fatal(e)
	}
	request := func(base, format string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"provider_id": "test", "base_url": base, "api_format": format})
		return call(h, "POST", "/api/runtime/providers/models", string(body))
	}
	response := request(origin.URL+"/v1", "responses")
	if response.Code != 200 || !strings.Contains(response.Body.String(), "synthetic-model") || strings.Contains(response.Body.String(), input.Token) {
		t.Fatal(response.Code, response.Body.String())
	}
	if response = request(other.URL, "responses"); response.Code != 400 || stolen.Load() {
		t.Fatal("saved key sent to edited address", response.Code)
	}
	if response = request(origin.URL+"/v1", "anthropic_messages"); response.Code != 400 {
		t.Fatal("saved key reused with different auth protocol", response.Code)
	}
	input.BaseURL = other.URL
	input.Token = ""
	if _, e = s.SaveRuntime("providers", input); e == nil {
		t.Fatal("changed endpoint retained previous key")
	}
	if hit.Load() != 1 {
		t.Fatal(hit.Load())
	}
}

func TestProviderModelErrorsDoNotEchoUpstreamSecrets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"error":"synthetic-private-token"}`))
	}))
	defer server.Close()
	s := testStore(t)
	h, _ := NewHandler(s, t.TempDir(), "127.0.0.1:39190")
	body, _ := json.Marshal(map[string]string{"base_url": server.URL, "api_format": "chat_completions", "token": "synthetic-private-token"})
	response := call(h, "POST", "/api/runtime/providers/models", string(body))
	if response.Code != 502 || strings.Contains(response.Body.String(), "synthetic-private-token") {
		t.Fatal(response.Code, response.Body.String())
	}
}
