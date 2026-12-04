package platform

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
)

func TestGoalParksOnlyUnavailablePrerequisitesAndKeepsReproducedChain(t *testing.T) {
	for _, tc := range []struct {
		name, goal, additional string
		pending                bool
		want                   string
	}{
		{"production_required", "必须在非Root真机上生产复验", "", false, "completed"},
		{"other_prerequisite", "按授权测试环境核对链路", "", false, "completed"},
		{"criterion_gap_without_pending_candidate", "当前Root测试机即可", "gap", false, "completed"},
		{"pending_candidate", "当前Root测试机即可", "", true, "queued"},
		{"authorized_environment_met", "允许Root准备、被动观察及ADB公开入口，真实App路径验收", "met", false, "completed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHostFixture(t)
			task, q := h.t, h.q
			task.Goal = tc.goal
			task.Validation.Candidates = []ValidationCandidate{{FindingID: "observed-chain", Status: "reproduced", Detail: "真实App路径与受控接收证据", EvidenceIDs: []string{"command-fixture"}}}
			if tc.pending {
				task.Validation.Candidates = append(task.Validation.Candidates, ValidationCandidate{FindingID: "unfinished", Status: "pending"})
			}
			if err := h.rt.store.transaction(func(tx *sql.Tx) error {
				return save(tx, "device_ui_action", "environment-action", uiAction{ID: "environment-action", ProjectID: task.ProjectID, TaskID: task.ID, RunID: h.run.ID, Action: "tap", Status: "completed", BeforeID: "before", AfterID: "after"})
			}); err != nil {
				t.Fatal(err)
			}
			status := "continue"
			criteria := []GoalCriterion{{Requirement: "真实App路径已复现", Status: "met", Detail: "已核对宿主观察", EvidenceIDs: []string{"command-fixture"}}}
			if tc.additional == "met" {
				status = "achieved"
			} else {
				criteria = append(criteria, GoalCriterion{Requirement: "当前无法提供的额外验收环境", Status: "blocked", Detail: "需要另一台符合条件的设备"})
				if tc.additional == "gap" {
					criteria = append(criteria, GoalCriterion{Requirement: "可继续核对的正常业务对照", Status: "gap", Detail: "可在当前设备执行"})
				}
			}
			review := GoalReview{GoalHash: taskGoalHash(task), Status: status, Summary: "已有完整链；按当前目标核对剩余条件", Criteria: criteria, NextActions: []string{"条件具备后核对额外环境"}}
			if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") }); err != nil {
				t.Fatal(err)
			}
			if task.Status != tc.want {
				t.Fatalf("got %s, want %s: %+v", task.Status, tc.want, task.GoalReview)
			}
			if tc.want == "completed" && tc.additional != "met" && task.GoalReview.Status != "blocked" {
				t.Fatal(task.GoalReview)
			}
			if task.Validation.Candidates[0].Status != "reproduced" || len(task.Validation.Candidates[0].EvidenceIDs) != 1 || task.Goal != tc.goal {
				t.Fatal("rewrote proof or user goal")
			}
		})
	}
}

func TestGoalReadReturnsCurrentHashWithoutChangingHistoricalTask(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "reverse")
	mutateTask(t, s, task.ID, func(v *Task) {
		v.Status = "completed"
		v.Goal = "必须生产包、非Root、关闭USB调试复验"
		v.GoalReview = &GoalReview{GoalHash: taskGoalHash(*v), Status: "achieved"}
	})
	before, _ := s.Task(task.ID)
	response := call(testHandler(t, s), "GET", "/api/tasks/"+task.ID+"/goal", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var current map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &current); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Task(task.ID)
	if current["goal"] != before.Goal || current["goal_hash"] != taskGoalHash(before) || after.Goal != before.Goal || after.Status != "completed" {
		t.Fatal("read changed a historical goal")
	}
	if !strings.Contains(taskAcceptancePolicy(), "必须保留") || !strings.Contains(runtimeBootstrapPrompt(validationModule), "不额外要求非Root真机") {
		t.Fatal("fresh and resumed instructions lost environment authority")
	}
}

func TestAcceptanceDefaultsUpgradeWithoutChangingCustomizedOrDisabledRoles(t *testing.T) {
	for _, customized := range []bool{false, true} {
		t.Run(map[bool]string{false: "builtin", true: "customized"}[customized], func(t *testing.T) {
			s := testStore(t)
			if _, err := EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
				t.Fatal(err)
			}
			if err := s.transaction(func(tx *sql.Tx) error {
				item, err := get[RuntimeItem](tx, "runtime_agents", "runtime_agents:client-lead")
				if err != nil {
					return err
				}
				meta, err := get[defaultsMeta](tx, "runtime_meta", "runtime_meta:defaults")
				if err != nil {
					return err
				}
				item.Content = "生产验收必须非Root"
				item.BuiltinVersion = 27
				item.Enabled = false
				meta.Hashes["agents/client-lead"] = defaultItemHash(item)
				if customized {
					item.Content += "；用户自定义要求"
				}
				if err = save(tx, "runtime_agents", "runtime_agents:client-lead", item); err != nil {
					return err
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
			role, _ := runtimeItemByID(cfg["agents"], "client-lead")
			if role.Enabled {
				t.Fatal("disabled role was enabled")
			}
			if customized {
				if role.Content != "生产验收必须非Root；用户自定义要求" || role.BuiltinVersion != 27 {
					t.Fatal("customized role overwritten")
				}
			} else if role.BuiltinVersion != 36 || !strings.Contains(role.Content, "不追加非Root真机") {
				t.Fatal("builtin role did not upgrade", role.BuiltinVersion)
			}
		})
	}
}
