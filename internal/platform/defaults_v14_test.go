package platform

import (
	"database/sql"
	"strings"
	"testing"

	"baiz/internal/agent"
)

func TestV14WorkflowSkillsUpgradeOnlyTrackedUnmodifiedContent(t *testing.T) {
	for _, edited := range []bool{false, true} {
		t.Run(map[bool]string{false: "untouched", true: "edited"}[edited], func(t *testing.T) {
			s := testStore(t)
			if _, err := EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
				t.Fatal(err)
			}
			if err := s.transaction(func(tx *sql.Tx) error {
				item, e := get[RuntimeItem](tx, "runtime_skills", "runtime_skills:android-dynamic")
				if e != nil {
					return e
				}
				meta, e := get[defaultsMeta](tx, "runtime_meta", "runtime_meta:defaults")
				if e != nil {
					return e
				}
				item.Content = "legacy dynamic instruction"
				item.BuiltinVersion = 13
				item.Enabled = false
				meta.Hashes["skills/android-dynamic"] = defaultItemHash(item)
				if edited {
					item.Content += " user-local-change"
				}
				if e = save(tx, "runtime_skills", "runtime_skills:"+item.ID, item); e != nil {
					return e
				}
				return save(tx, "runtime_meta", "runtime_meta:defaults", meta)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
				t.Fatal(err)
			}
			cfg, err := s.RuntimeConfig()
			if err != nil {
				t.Fatal(err)
			}
			item, _ := runtimeItemByID(cfg["skills"], "android-dynamic")
			if item.Enabled || edited && item.Content != "legacy dynamic instruction user-local-change" || !edited && !strings.Contains(item.Content, "runtime-investigation") {
				t.Fatal(item)
			}
		})
	}
}

func TestResumedNativeThreadKeepsItsObservedRoleAndAssignment(t *testing.T) {
	for _, reported := range []string{"", "expert"} {
		task := Task{CapabilityUses: []CapabilityUse{{ID: "old", Kind: "agent", Source: "native_agent", ThreadID: "existing-child", RunID: "old-run", CapabilityID: "expert", Name: "专家", ParentThreadID: "root", AssignmentID: "assignment-original", Status: "failed"}}}
		recordSubagentRole(&task, RuntimeRun{ID: "new-run", Module: "reverse"}, agent.SubagentEvent{Kind: "turn", ThreadID: "existing-child", Role: reported, Status: "running"}, &RuntimeBundle{Subagents: []RuntimeItem{{ID: "expert", Name: "专家"}}})
		last := task.CapabilityUses[len(task.CapabilityUses)-1]
		if last.CapabilityID != "expert" || last.AssignmentID != "assignment-original" || last.ParentThreadID != "root" {
			t.Fatal(last)
		}
	}
}
