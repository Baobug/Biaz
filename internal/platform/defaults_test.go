package platform

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
)

func fakeToolchain() Toolchain {
	return Toolchain{JavaHome: "/opt/test-jdk", UV: "/opt/test/uv", Tools: []ToolStatus{{ID: "jadx", Name: "jadx", Path: "/opt/test/jadx", Available: true}}}
}

func runtimeItemByID(items []RuntimeItem, id string) (RuntimeItem, bool) {
	for _, item := range items {
		if item.ID == id {
			return item, true
		}
	}
	return RuntimeItem{}, false
}

func deleteRuntimeRecord(t *testing.T, s *Store, kind, id string) {
	t.Helper()
	if e := s.transaction(func(tx *sql.Tx) error {
		_, e := tx.Exec("DELETE FROM records WHERE id=? AND kind=?", id, kind)
		return e
	}); e != nil {
		t.Fatal(e)
	}
}

func TestDefaultManifestValid(t *testing.T) {
	m, e := loadDefaultManifest()
	if e != nil {
		t.Fatal(e)
	}
	if m.Version != 36 || len(m.Skills) != 21 || len(m.Agents) != 20 || len(m.MCP) != 0 {
		t.Fatalf("unexpected manifest shape: %+v", m)
	}
	for _, a := range m.Agents {
		if len(a.SubagentIDs)+len(a.SkillIDs)+len(a.MCPIDs)+len(a.OptionalMCPIDs) != 0 {
			t.Fatalf("default %s still binds capabilities", a.ID)
		}
		if a.ID == "client-lead" || a.ID == "server-lead" {
			if a.Role != "orchestrator" {
				t.Fatalf("lead role lost: %+v", a)
			}
		} else if a.Role != "specialist" {
			t.Fatalf("specialist role lost: %+v", a)
		}
	}

}

func TestDefaultManifestUsesUnboundRoles(t *testing.T) {
	base := func() defaultsManifest {
		return defaultsManifest{Version: 6, Agents: []defaultAgentItem{{ID: "expert", Name: "Expert", File: "agents/evidence-review.md", Role: "specialist"}, {ID: "lead", Name: "Lead", File: "agents/client-lead.md", Role: "orchestrator"}}}
	}
	m := base()
	if e := validateDefaultManifest(&m); e != nil {
		t.Fatal("unbound orchestrator rejected", e)
	}
	for name, mutate := range map[string]func(*defaultsManifest){
		"unknown role":       func(m *defaultsManifest) { m.Agents[0].Role = "manager" },
		"duplicate id":       func(m *defaultsManifest) { m.Agents[1].ID = "expert" },
		"bound children":     func(m *defaultsManifest) { m.Agents[1].SubagentIDs = []string{"expert"} },
		"bound skill":        func(m *defaultsManifest) { m.Agents[0].SkillIDs = []string{"skill"} },
		"bound mcp":          func(m *defaultsManifest) { m.Agents[0].MCPIDs = []string{"tool"} },
		"bound optional mcp": func(m *defaultsManifest) { m.Agents[0].OptionalMCPIDs = []string{"tool"} },
	} {
		m := base()
		mutate(&m)
		if e := validateDefaultManifest(&m); e == nil {
			t.Fatal("invalid manifest accepted", name)
		}
	}
}

func TestDefaultHashAcceptsV1Specialists(t *testing.T) {
	specialist := RuntimeItem{ID: "x", Name: "X", Content: "c", Role: "specialist", SkillIDs: []string{"s"}}
	if !defaultItemMatches(defaultItemHashV1(specialist), specialist) || !defaultItemMatches(defaultItemHash(specialist), specialist) {
		t.Fatal("specialist v1/v2 hash not accepted")
	}
	lead := RuntimeItem{ID: "x", Name: "X", Content: "c", Role: "orchestrator", SkillIDs: []string{"s"}, SubagentIDs: []string{"y"}}
	if defaultItemMatches(defaultItemHashV1(lead), lead) {
		t.Fatal("orchestrator matched the v1 hash")
	}
	if !defaultItemMatches(defaultItemHash(lead), lead) {
		t.Fatal("orchestrator v2 hash not accepted")
	}
}

func TestV1DefaultHashesStayBuiltin(t *testing.T) {
	s := testStore(t)
	tc := fakeToolchain()
	if _, e := EnsureRuntimeDefaults(s, tc, false); e != nil {
		t.Fatal(e)
	}
	agent, ok := runtimeItemByID(mustRuntimeItems(t, s, "agents"), "mobile-reverse")
	if !ok {
		t.Fatal("seeded agent missing")
	}
	if e := s.transaction(func(tx *sql.Tx) error {
		meta, e := get[defaultsMeta](tx, "runtime_meta", "runtime_meta:defaults")
		if e != nil {
			return e
		}
		meta.Hashes["agents/mobile-reverse"] = defaultItemHashV1(agent)
		return save(tx, "runtime_meta", "runtime_meta:defaults", meta)
	}); e != nil {
		t.Fatal(e)
	}
	status, e := RuntimeDefaultsStatus(s, tc)
	if e != nil {
		t.Fatal(e)
	}
	for _, item := range status.Items {
		if item.Kind == "agents" && item.ID == "mobile-reverse" {
			if item.Customized {
				t.Fatal("unchanged v1 specialist reported as customized")
			}
			return
		}
	}
	t.Fatal("agent status missing")
}

func TestEnsureRuntimeDefaultsSeedsWithoutOverwriting(t *testing.T) {
	s := testStore(t)
	tc := fakeToolchain()
	report, e := EnsureRuntimeDefaults(s, tc, false)
	if e != nil {
		t.Fatal(e)
	}
	if len(report.Seeded) != 41 {
		t.Fatalf("seeded %v", report.Seeded)
	}
	cfg, e := s.RuntimeConfig()
	if e != nil {
		t.Fatal(e)
	}
	if len(cfg["mcp"]) != 0 || len(cfg["skills"]) != 21 || len(cfg["agents"]) != 20 {
		t.Fatalf("unexpected config counts: %d/%d/%d", len(cfg["mcp"]), len(cfg["skills"]), len(cfg["agents"]))
	}

	agent, _ := runtimeItemByID(cfg["agents"], "mobile-reverse")
	if !agent.Builtin || len(agent.OptionalMCPIDs)+len(agent.SkillIDs)+len(agent.SubagentIDs) != 0 {
		t.Fatalf("agent not seeded correctly: %+v", agent)
	}
	var body string
	if e = s.db.QueryRow("SELECT group_concat(body) FROM records").Scan(&body); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(body, "127.0.0.1,localhost") {
		t.Fatal("MCP environment stored in plaintext")
	}
	again, e := EnsureRuntimeDefaults(s, tc, false)
	if e != nil {
		t.Fatal(e)
	}
	if len(again.Seeded) != 0 || len(again.Existing) != 41 {
		t.Fatalf("second seed not idempotent: %+v", again)
	}

	skill, _ := runtimeItemByID(cfg["skills"], "android-reverse")
	edited := skill.Content + "\n用户补充内容"
	if _, e = s.SaveRuntime("skills", RuntimeInput{RuntimeItem: RuntimeItem{ID: skill.ID, Name: "自定义名称", Enabled: false, Content: edited}}); e != nil {
		t.Fatal(e)
	}
	updated, _ := s.RuntimeConfig()
	got, _ := runtimeItemByID(updated["skills"], "android-reverse")
	if !got.Builtin || got.BuiltinVersion != 36 || got.Enabled || got.Name != "自定义名称" || got.Content != edited {
		t.Fatalf("user edit or builtin provenance lost: %+v", got)
	}
	if _, e = EnsureRuntimeDefaults(s, tc, false); e != nil {
		t.Fatal(e)
	}
	updated, _ = s.RuntimeConfig()
	if after, _ := runtimeItemByID(updated["skills"], "android-reverse"); after.Content != edited || after.Enabled {
		t.Fatal("startup seed overwrote user edit")
	}

	deleteRuntimeRecord(t, s, "runtime_agents", "runtime_agents:evidence-review")
	startup, e := EnsureRuntimeDefaults(s, tc, false)
	if e != nil {
		t.Fatal(e)
	}
	if len(startup.Seeded) != 0 || !slices.Contains(startup.Skipped, "agents/evidence-review") {
		t.Fatalf("startup resurrected deleted item: %+v", startup)
	}
	if _, ok := runtimeItemByID(mustRuntimeItems(t, s, "agents"), "evidence-review"); ok {
		t.Fatal("deleted agent was resurrected")
	}
	repair, e := EnsureRuntimeDefaults(s, tc, true)
	if e != nil {
		t.Fatal(e)
	}
	if !slices.Contains(repair.Seeded, "agents/evidence-review") {
		t.Fatalf("repair did not restore agent: %+v", repair)
	}
}

func TestSaveRuntimePreservesCRLFSkillFrontmatter(t *testing.T) {
	s := testStore(t)
	content := "---\r\nname: fixture\r\ndescription: fixture skill\r\n---\r\n\r\nKeep this body.\r\n"
	got, err := s.SaveRuntime("skills", RuntimeInput{RuntimeItem: RuntimeItem{ID: "fixture", Name: "Fixture", Enabled: true, Content: content}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != content {
		t.Fatal("CRLF frontmatter was duplicated or the skill content changed")
	}
}

func mustRuntimeItems(t *testing.T, s *Store, kind string) []RuntimeItem {
	t.Helper()
	cfg, e := s.RuntimeConfig()
	if e != nil {
		t.Fatal(e)
	}
	return cfg[kind]
}

func TestJadxCLIReportsMissingDependenciesWithoutGUI(t *testing.T) {
	s := testStore(t)
	report, e := EnsureRuntimeDefaults(s, Toolchain{}, false)
	if e != nil || report.JadxCLIReady || len(report.Seeded) != 41 {
		t.Fatalf("unexpected CLI defaults report: %+v %v", report, e)
	}
	cfg, _ := s.RuntimeConfig()
	if len(cfg["mcp"]) != 0 {
		t.Fatal("GUI bridge unexpectedly seeded")
	}
	status, e := RuntimeDefaultsStatus(s, Toolchain{})
	if e != nil {
		t.Fatal(e)
	}
	if len(status.Warnings) != 2 {
		t.Fatalf("missing CLI dependencies not explained: %+v", status)
	}
	for _, warning := range status.Warnings {
		if strings.Contains(warning, "GUI") || strings.Contains(warning, "8650") || strings.Contains(warning, "uv") {
			t.Fatal("obsolete GUI dependency warning", warning)
		}
	}
}

func TestRuntimeDefaultsStatusTracksCustomization(t *testing.T) {
	s := testStore(t)
	tc := fakeToolchain()
	if _, e := EnsureRuntimeDefaults(s, tc, false); e != nil {
		t.Fatal(e)
	}
	status, e := RuntimeDefaultsStatus(s, tc)
	if e != nil {
		t.Fatal(e)
	}
	if status.Version != 36 || len(status.Items) != 41 || !status.JadxCLIReady {
		t.Fatalf("unexpected status: %+v", status)
	}
	if len(status.Warnings) != 0 {
		t.Fatal("valid CLI should not require a GUI")
	}
	skill, _ := runtimeItemByID(mustRuntimeItems(t, s, "skills"), "android-reverse")
	if _, e = s.SaveRuntime("skills", RuntimeInput{RuntimeItem: RuntimeItem{ID: skill.ID, Name: skill.Name, Enabled: true, Content: "custom"}}); e != nil {
		t.Fatal(e)
	}
	status, e = RuntimeDefaultsStatus(s, tc)
	if e != nil {
		t.Fatal(e)
	}
	for _, item := range status.Items {
		if item.Kind == "skills" && item.ID == "android-reverse" {
			if !item.Installed || !item.Customized || item.Status != "customized" {
				t.Fatalf("customized default not detected: %+v", item)
			}
			return
		}
	}
	t.Fatal("skill state missing")
}

func TestRuntimeBuiltinFlagsAreServerControlled(t *testing.T) {
	s := testStore(t)
	skill, e := s.SaveRuntime("skills", RuntimeInput{RuntimeItem: RuntimeItem{ID: "custom", Name: "Custom", Enabled: true, Content: "x", Builtin: true, BuiltinVersion: 99}})
	if e != nil {
		t.Fatal(e)
	}
	if skill.Builtin || skill.BuiltinVersion != 0 {
		t.Fatalf("client forged builtin flags: %+v", skill)
	}
	mcp, e := s.SaveRuntime("mcp", RuntimeInput{RuntimeItem: RuntimeItem{ID: "tool", Name: "Tool", Enabled: true, Transport: "stdio", Command: "x", Optional: true}})
	if e != nil {
		t.Fatal(e)
	}
	if mcp.Optional {
		t.Fatal("client forged optional MCP")
	}
}

func TestEnabledCatalogIgnoresLegacyBindings(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	p = executionProject(t, s, p)
	saveProvider(t, s)
	saveSkill(t, s, "a")
	saveSkill(t, s, "b")
	// Simulate a stored pre-v3 role, including a dangling mandatory reference.
	if e := s.transaction(func(tx *sql.Tx) error {
		return save(tx, "runtime_agents", "runtime_agents:audit", RuntimeItem{ID: "audit", Name: "Audit", Enabled: true, Content: "legacy", Role: "orchestrator", SkillIDs: []string{"b", "missing"}, SubagentIDs: []string{"missing"}})
	}); e != nil {
		t.Fatal(e)
	}
	if _, e := s.SaveRuntime("skills", RuntimeInput{RuntimeItem: RuntimeItem{ID: "b", Name: "B", Enabled: false, Content: "b"}}); e != nil {
		t.Fatal(e)
	}
	task, e := s.CreateTaskWithOptions(p.ID, "auto", "backend", "https://api.baiz.test/x", "goal", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test", AgentID: "audit", TimeoutSeconds: 30}})
	if e != nil || len(task.Runtime.Skills) != 1 || task.Runtime.Skills[0].ID != "a" {
		t.Fatalf("legacy binding constrained catalog: %+v %v", task.Runtime, e)
	}
	config, e := s.RuntimeConfig()
	if e != nil {
		t.Fatal(e)
	}
	if len(config["agents"][0].SkillIDs)+len(config["agents"][0].SubagentIDs) != 0 {
		t.Fatal("legacy bindings exposed as current configuration")
	}
	h, e := NewHandler(s, t.TempDir(), "127.0.0.1:39190")
	if e != nil {
		t.Fatal(e)
	}
	w := call(h, "DELETE", "/api/runtime/config/skills/b", "")
	if w.Code != 200 {
		t.Fatalf("obsolete role binding blocks deletion: %d %s", w.Code, w.Body)
	}
	if after, e := s.Task(task.ID); e != nil || len(after.Runtime.Skills) != 1 {
		t.Fatal("template deletion changed task snapshot", e)
	}
}
