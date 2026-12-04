package platform

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResearchAgentIsTaskSubagentOnly(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	p = executionProject(t, s, p)
	saveProvider(t, s)
	if _, err := EnsureRuntimeDefaults(s, fakeToolchain(), false); err != nil {
		t.Fatal(err)
	}
	// Older stores have no flag; the reserved role must still normalize to child-only.
	if err := s.transaction(func(tx *sql.Tx) error {
		v, err := get[RuntimeItem](tx, "runtime_agents", "runtime_agents:"+capabilityResearchAgentID)
		if err != nil {
			return err
		}
		v.SubagentOnly = false
		return save(tx, "runtime_agents", "runtime_agents:"+v.ID, v)
	}); err != nil {
		t.Fatal(err)
	}
	config, err := s.RuntimeConfig()
	if err != nil {
		t.Fatal(err)
	}
	role, _ := runtimeItemByID(config["agents"], capabilityResearchAgentID)
	if !role.SubagentOnly {
		t.Fatal("legacy research role remained selectable as task root")
	}
	for _, selection := range []ExecutionSelection{{ProviderID: "test", AgentID: capabilityResearchAgentID, TimeoutSeconds: 30}, {ProviderID: "test", AgentID: "server-lead", ClientAgentID: capabilityResearchAgentID, TimeoutSeconds: 30}} {
		if _, err = s.CreateTaskWithOptions(p.ID, "invalid root", "both", "https://api.baiz.test/x", "goal", TaskOptions{Mode: "native", Runtime: selection}); err == nil || !strings.Contains(err.Error(), "子 Agent") {
			t.Fatal("child-only role used as root", err)
		}
	}
	task, err := s.CreateTaskWithOptions(p.ID, "parent task", "backend", "https://api.baiz.test/x", "goal", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test", AgentID: "server-lead", TimeoutSeconds: 30}})
	if err != nil {
		t.Fatal(err)
	}
	child, ok := runtimeItemByID(task.Runtime.Subagents, capabilityResearchAgentID)
	if !ok || !child.SubagentOnly {
		t.Fatal("research child not registered in task")
	}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	spec, _, err := rt.prepare(task, "backend", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	roleFile := []byte(nativeRoleText(spec, capabilityResearchAgentID))
	if !strings.Contains(string(roleFile), "不得决定根任务完成") || !strings.Contains(string(roleFile), "discovery_location") {
		t.Fatal("child boundary or detailed recording policy missing")
	}
	root, _ := os.ReadFile(filepath.Join(spec.Workspace, "AGENTS.md"))
	if !strings.Contains(string(root), "按任务节奏派发") || !strings.Contains(string(root), "先登记详细原始情报") {
		t.Fatal("parent task lacks research handoff instructions")
	}
}

func TestIntelDetailsArePreservedEncryptedAndValidated(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	p = executionProject(t, s, p)
	task := testTask(t, s, p, "backend")
	details := &IntelDetails{DiscoveryLocation: "sources/com/example/Profile.java:42", DiscoveryMethod: "jadx CLI + rg", Evidence: "synthetic-private-evidence", Purpose: "读取当前测试账号的自有档案", ValueLevel: "high", ValueReason: "可复用为身份与对象基线", Prerequisites: "自有账号和明确会话", PotentialUse: "只读验证自有对象范围", Limitations: "未证明任何业务边界突破", NextValidation: "核对会话对应账号及对象归属", ObservedAt: "2026-10-20T11:00:00+08:00"}
	item, err := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "credential", Value: "synthetic-credential", Details: details})
	if err != nil {
		t.Fatal(err)
	}
	var body string
	s.db.QueryRow("SELECT body FROM intelligence WHERE id=?", item.ID).Scan(&body)
	if strings.Contains(body, details.Evidence) || strings.Contains(body, details.DiscoveryLocation) {
		t.Fatal("credential details were not encrypted")
	}
	items, err := s.TaskIntelligence(p.ID, task.ID)
	if err != nil || items[0].Details == nil || items[0].Details.Purpose != details.Purpose || items[0].Details.ValueLevel != "high" {
		t.Fatal("details did not round-trip", err)
	}
	current, _ := s.Task(task.ID)
	if len(current.Findings) != 0 {
		t.Fatal("high research value promoted to business vulnerability")
	}
	for _, badDetails := range []*IntelDetails{{ValueLevel: "critical"}, {ObservedAt: "yesterday"}, {Evidence: strings.Repeat("x", 16001)}} {
		if _, err = s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "note", Value: "bad", Details: badDetails}); err == nil {
			t.Fatal("invalid details accepted")
		}
	}
}

func TestMCPEnrichesCompatibleDetailsAndRetainsConflicts(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	p = executionProject(t, s, p)
	task := testTask(t, s, p, "backend")
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	session := &intelSession{projectID: p.ID, taskID: task.ID, secrets: newSecretSet()}
	input := IntelInput{Type: "component", Value: "OkHttp", Version: "4.12", Source: "synthetic"}
	first, err := rt.addIntelRecord(session, input)
	if err != nil {
		t.Fatal(err)
	}
	original := first["item"].(Intelligence)
	input.Details = &IntelDetails{DiscoveryLocation: "Api.java:42", Purpose: "HTTP 客户端", ValueLevel: "unknown"}
	second, err := rt.addIntelRecord(session, input)
	if err != nil || second["updated"] != true || second["item"].(Intelligence).ID != original.ID {
		t.Fatal("new details were discarded or duplicated", second, err)
	}
	input.Details = &IntelDetails{ValueLevel: "medium", ValueReason: "可帮助定位统一鉴权与请求链路"}
	third, err := rt.addIntelRecord(session, input)
	if err != nil || third["updated"] != true {
		t.Fatal(third, err)
	}
	enriched := third["item"].(Intelligence)
	if enriched.Details.DiscoveryLocation != "Api.java:42" || enriched.Details.Purpose != "HTTP 客户端" || enriched.Details.ValueReason == "" {
		t.Fatal("compatible observations overwritten")
	}
	input.Details = &IntelDetails{DiscoveryLocation: "Other.java:9", Purpose: "其他观察"}
	conflict, err := rt.addIntelRecord(session, input)
	if err != nil || conflict["duplicate"] != false || conflict["item"].(Intelligence).ID == original.ID {
		t.Fatal("conflicting discovery replaced prior observation", err)
	}
	items, _ := s.TaskIntelligence(p.ID, task.ID)
	if len(items) != 2 {
		t.Fatal("incorrect enrichment count", len(items))
	}
}
