package platform

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestLocalConfigReturnsOriginalCredentialsWhilePrimaryRecordsStayEncrypted(t *testing.T) {
	s := testStore(t)
	key := `synthetic-provider-key-original-<&>"value`
	provider, err := s.SaveRuntime("providers", RuntimeInput{RuntimeItem: RuntimeItem{ID: "visible", Name: "Local Provider", Enabled: true, BaseURL: "https://example.invalid/v1", Model: "fixture"}, Token: key})
	if err != nil || provider.Token != key {
		t.Fatal("saved key not returned verbatim", err)
	}
	environment := map[string]string{"SERVICE_TOKEN": "synthetic-MCP-secret-\n\"quoted\"&中文"}
	mcp, err := s.SaveRuntime("mcp", RuntimeInput{RuntimeItem: RuntimeItem{ID: "local", Name: "Local MCP", Enabled: true, Transport: "stdio", Command: "fixture-mcp"}, Environment: &environment})
	if err != nil || !reflect.DeepEqual(mcp.Environment, environment) {
		t.Fatal("saved environment not returned", err)
	}
	bearer, err := s.SaveRuntime("mcp", RuntimeInput{RuntimeItem: RuntimeItem{ID: "remote", Name: "Remote MCP", Enabled: true, Transport: "http", URL: "http://127.0.0.1:9999/mcp"}, Token: "synthetic-bearer-original"})
	if err != nil || bearer.Token != "synthetic-bearer-original" {
		t.Fatal(err)
	}
	response := call(testHandler(t, s), "GET", "/api/runtime/config", "")
	var cfg map[string][]RuntimeItem
	if err = json.Unmarshal(response.Body.Bytes(), &cfg); err != nil || response.Code != 200 {
		t.Fatal(response.Code, err)
	}
	if len(cfg["providers"]) != 1 || cfg["providers"][0].Token != key {
		t.Fatal("configuration reload concealed key")
	}
	for _, item := range cfg["mcp"] {
		if item.ID == "local" && !reflect.DeepEqual(item.Environment, environment) {
			t.Fatal("configuration reload concealed environment")
		}
	}
	err = s.transaction(func(tx *sql.Tx) error {
		for _, kind := range []string{"providers", "mcp"} {
			items, err := list[RuntimeItem](tx, "runtime_"+kind)
			if err != nil {
				return err
			}
			for _, item := range items {
				if item.Token != "" || item.Environment != nil {
					t.Fatal("response values copied into primary record")
				}
			}
		}
		var data string
		if err := tx.QueryRow("SELECT group_concat(body) FROM records WHERE kind='runtime_secret'").Scan(&data); err != nil {
			return err
		}
		if strings.Contains(data, key) || strings.Contains(data, "synthetic-bearer-original") || strings.Contains(data, "synthetic-MCP-secret-") {
			t.Fatal("encrypted primary credential store changed")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Explicit clear takes precedence over a form that still contains the visible value.
	cleared, err := s.SaveRuntime("providers", RuntimeInput{RuntimeItem: provider, Token: key, ClearToken: true})
	if err != nil || cleared.Token != "" || cleared.CredentialConfigured {
		t.Fatal("visible key could not be cleared", err)
	}
	cleared, err = s.SaveRuntime("mcp", RuntimeInput{RuntimeItem: mcp, Environment: &environment, ClearEnvironment: true})
	if err != nil || len(cleared.Environment) != 0 || cleared.EnvironmentRef != "" {
		t.Fatal("visible environment could not be cleared", err)
	}
}

func TestTaskCredentialsAndEveryRoleUseOriginalValuePolicy(t *testing.T) {
	s := testStore(t)
	environment := map[string]string{"SERVICE_TOKEN": "synthetic-task-mcp-original"}
	if _, err := s.SaveRuntime("mcp", RuntimeInput{RuntimeItem: RuntimeItem{ID: "task-mcp", Name: "Task MCP", Enabled: true, Transport: "stdio", Command: "fixture-mcp"}, Environment: &environment}); err != nil {
		t.Fatal(err)
	}
	saveAgent(t, s, "expert", "specialist", nil, nil, nil, nil)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	rt.intelURL = "http://127.0.0.1:39190"
	spec, _, err := rt.prepare(task, "backend", "synthetic-internal-task-token", nil)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(spec.Workspace, "runtime-credentials.json")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var values taskRuntimeCredentials
	if err = json.Unmarshal(raw, &values); err != nil {
		t.Fatal(err)
	}
	if values.Provider["api_key"] != "synthetic-provider-secret-123" || !strings.Contains(string(raw), environment["SERVICE_TOKEN"]) || !strings.Contains(string(raw), "synthetic-internal-task-token") {
		t.Fatal("task credentials substituted or omitted")
	}
	info, err := os.Stat(file)
	// Windows permissions come from the parent ACL, not Unix mode bits.
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("task credential file permissions", err)
	}
	for _, system := range append([]string{spec.System}, func() []string {
		out := []string{}
		for _, role := range spec.Roles {
			out = append(out, role.Instructions)
		}
		return out
	}()...) {
		if !strings.Contains(system, "runtime-credentials.json") || !strings.Contains(system, "不替换为星号") {
			t.Fatal("original-value policy missing from a role")
		}
	}
}
