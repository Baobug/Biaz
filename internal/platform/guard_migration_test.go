package platform

import (
	"database/sql"
	"testing"
)

func TestAuditorUpgradePreservesDisabledStateAndUserEdits(t *testing.T) {
	for _, customized := range []bool{false, true} {
		t.Run(map[bool]string{false: "untouched", true: "customized"}[customized], func(t *testing.T) {
			s := testStore(t)
			if _, err := EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
				t.Fatal(err)
			}
			if err := s.transaction(func(tx *sql.Tx) error {
				role, err := get[RuntimeItem](tx, "runtime_agents", "runtime_agents:guard-auditor")
				if err != nil {
					return err
				}
				meta, err := get[defaultsMeta](tx, "runtime_meta", "runtime_meta:defaults")
				if err != nil {
					return err
				}
				role.Content = "legacy auditor"
				role.Enabled = false
				role.BuiltinVersion = 7
				meta.Hashes["agents/guard-auditor"] = defaultItemHash(role)
				meta.ManifestVersion = 7
				if customized {
					role.Content += " with user edits"
				}
				if err := save(tx, "runtime_agents", "runtime_agents:guard-auditor", role); err != nil {
					return err
				}
				return save(tx, "runtime_meta", "runtime_meta:defaults", meta)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
				t.Fatal(err)
			}
			config, err := s.RuntimeConfig()
			if err != nil {
				t.Fatal(err)
			}
			for _, role := range config["agents"] {
				if role.ID == guardAuditorAgentID {
					if role.Enabled {
						t.Fatal("disabled auditor re-enabled")
					}
					if customized && (role.Content != "legacy auditor with user edits" || role.BuiltinVersion != 7) {
						t.Fatal("user edits overwritten", role)
					}
					if !customized && (role.Content == "legacy auditor" || role.BuiltinVersion != 36) {
						t.Fatal("untouched auditor not migrated", role)
					}
				}
			}
		})
	}
}

func TestInterruptedAuditReviewIsRecoveredWithoutAResult(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	if err := s.transaction(func(tx *sql.Tx) error {
		return save(tx, "guard_review", "interrupted", GuardReview{ID: "interrupted", ProjectID: p.ID, TaskID: task.ID, Role: guardAuditorAgentID, Status: "running"})
	}); err != nil {
		t.Fatal(err)
	}
	root := s.Root
	s.Close()
	reopened, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	review, err := getReviewForTest(reopened, "interrupted")
	if err != nil || review.Status != "interrupted" || review.Result != nil {
		t.Fatal(review, err)
	}
}
