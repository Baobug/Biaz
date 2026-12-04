package platform

import (
	"slices"
	"strings"
	"testing"
)

func TestAutomaticAgentsResolveEachDirectionAndKeepCatalog(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	p = executionProject(t, s, p)
	saveProvider(t, s)
	if _, err := EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
		t.Fatal(err)
	}
	for _, module := range []string{"backend", "reverse", "both"} {
		task, err := s.CreateTaskWithOptions(p.ID, module, module, "https://api.baiz.test/x", "goal", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test"}})
		if err != nil {
			t.Fatal(err)
		}
		want := "server-lead"
		if module == "reverse" {
			want = "client-lead"
		}
		if task.Runtime.Agent.ID != want || task.Runtime.Selection.AgentID != want {
			t.Fatal("automatic root missing", module, task.Runtime.Agent.ID)
		}
		if module == "both" && (task.ClientRuntime == nil || task.ClientRuntime.Agent.ID != "client-lead") {
			t.Fatal("client direction reused server root")
		}
		for _, bundle := range []*RuntimeBundle{task.Runtime, task.ClientRuntime} {
			if bundle == nil {
				continue
			}
			ids := []string{}
			for _, sub := range bundle.Subagents {
				ids = append(ids, sub.ID)
			}
			for _, required := range []string{"mobile-reverse", "sql-injection", "web-api-recon", "evidence-review", "mobile-secrets", "api-authorization", "sensitive-exposure", capabilityResearchAgentID, guardAuditorAgentID} {
				if !slices.Contains(ids, required) {
					t.Fatal("automatic selection lost builtin expert", required)
				}
			}
			if len(bundle.Skills) != 21 || bundle.CapabilityMode != "auto" {
				t.Fatal("automatic capabilities lost")
			}
		}
	}
}

func TestCustomAgentOverrideKeepsOtherDirectionAutomaticAndSnapshotFrozen(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	p = executionProject(t, s, p)
	saveProvider(t, s)
	if _, err := EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
		t.Fatal(err)
	}
	saveAgent(t, s, "custom", "specialist", nil, nil, nil, nil)
	task, err := s.CreateTaskWithOptions(p.ID, "custom root", "both", "https://api.baiz.test/x", "goal", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test", AgentID: "custom"}})
	if err != nil || task.Runtime.Agent.ID != "custom" || task.ClientRuntime == nil || task.ClientRuntime.Agent.ID != "client-lead" {
		t.Fatal("custom/default direction resolution failed", err)
	}
	oldContent := task.ClientRuntime.Agent.Content
	if _, err = s.SaveRuntime("agents", RuntimeInput{RuntimeItem: RuntimeItem{ID: "client-lead", Name: "changed", Content: "changed", Enabled: false, Role: "orchestrator"}}); err != nil {
		t.Fatal(err)
	}
	frozen, err := s.Task(task.ID)
	if err != nil || frozen.ClientRuntime.Agent.Content != oldContent {
		t.Fatal("existing direction snapshot changed", err)
	}
	future, err := s.CreateTaskWithOptions(p.ID, "disabled root", "reverse", "https://api.baiz.test/x", "goal", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test"}})
	if err != nil || future.Runtime.Agent.ID != "" || !strings.Contains(strings.Join(future.Runtime.Warnings, ""), "未安装或未启用") {
		t.Fatal("disabled default was silently re-enabled", err)
	}
}
