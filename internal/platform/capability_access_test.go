package platform

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
)

func TestEveryExecutionRoleAndDirectionReceivesEnabledCapabilities(t *testing.T) {
	s := testStore(t)
	project := executionProject(t, s, testProject(t, s))
	saveProvider(t, s)
	if _, err := EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
		t.Fatal(err)
	}
	saveAgent(t, s, "custom-root", "specialist", nil, nil, nil, nil)
	saveAgent(t, s, "custom-child", "specialist", nil, nil, nil, nil)
	saveSkill(t, s, "custom-skill")
	enabled, err := s.SaveRuntime("mcp", RuntimeInput{RuntimeItem: RuntimeItem{ID: "jadx-mcp", Name: "Enabled GUI bridge", Enabled: true, Transport: "http", URL: "http://127.0.0.1:9876"}})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a legacy builtin that the user has explicitly enabled.
	enabled.Builtin = true
	if err = s.transaction(func(tx *sql.Tx) error { return save(tx, "runtime_mcp", "runtime_mcp:jadx-mcp", enabled) }); err != nil {
		t.Fatal(err)
	}
	if _, err = EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
		t.Fatal(err)
	}
	cfg, err := s.RuntimeConfig()
	if err != nil {
		t.Fatal(err)
	}
	for _, server := range cfg["mcp"] {
		if server.ID == "jadx-mcp" && !server.Enabled {
			t.Fatal("startup disabled a configured MCP")
		}
	}
	if _, err = s.SaveRuntime("mcp", RuntimeInput{RuntimeItem: RuntimeItem{ID: "disabled", Name: "Explicitly disabled", Enabled: false, Transport: "http", URL: "http://127.0.0.1:9877"}}); err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTaskWithOptions(project.ID, "Capabilities", "both", "https://api.baiz.test/x", "goal", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test", AgentID: "custom-root"}})
	if err != nil {
		t.Fatal(err)
	}
	task.ValidationRuntime = task.Runtime
	task.Validation = &ValidationStage{Status: "running", Candidates: []ValidationCandidate{}}
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	rt.intelURL = "http://127.0.0.1:9878"
	for _, mode := range []string{"auto", ""} {
		for _, module := range []string{"backend", "reverse", "validation"} {
			t.Run(mode+"/"+module, func(t *testing.T) {
				bundle := runtimeForModule(task, module)
				bundle.CapabilityMode = mode
				spec, _, err := rt.prepare(task, module, "synthetic-task-token", nil)
				if err != nil {
					t.Fatal(err)
				}
				if spec.NoTools || spec.MaxDepth >= 0 {
					t.Fatal("execution agent has reduced privileges", spec.NoTools, spec.MaxDepth)
				}
				servers := []string{}
				for _, server := range spec.Servers {
					servers = append(servers, server.ID)
				}
				if !slices.Contains(servers, "jadx-mcp") || !slices.Contains(servers, reservedIntelMCPID) || slices.Contains(servers, "disabled") {
					t.Fatal("enabled capability filtered or disabled one enabled", servers)
				}
				roles := []string{}
				instructions := []string{spec.System}
				for _, role := range spec.Roles {
					roles = append(roles, role.ID)
					instructions = append(instructions, role.Instructions)
				}
				if !slices.Contains(roles, bundle.Agent.ID) || !slices.Contains(roles, "custom-child") {
					t.Fatal("selected root or specialist cannot be delegated", roles)
				}
				if slices.Contains(roles, guardAuditorAgentID) || slices.Contains(roles, intelRecorderAgentID) {
					t.Fatal("host postprocessor exposed as a recursive testing role")
				}
				for _, instruction := range instructions {
					if !strings.Contains(instruction, "同一任务的全部工具") || !strings.Contains(instruction, "可继续") || !strings.Contains(instruction, "jadx-mcp") {
						t.Fatal("role capability inheritance is not explicit")
					}
					for _, skill := range bundle.Skills {
						if !strings.Contains(instruction, ".agents/skills/"+skill.ID+"/SKILL.md") {
							t.Fatal("a role lost a skill", skill.ID)
						}
					}
				}
			})
		}
	}
}
