package platform

import (
	"database/sql"
	"testing"
	"time"
)

func TestFindingRetestCreatesIsolatedTaskAndKeepsFrozenCapabilities(t *testing.T) {
	s := testStore(t)
	source := confirmedArchiveTask(t, s)
	if _, e := EnsureRuntimeDefaults(s, fakeToolchain(), false); e != nil {
		t.Fatal(e)
	}
	job, e := s.startFindingRetest(source.ID, source.Findings[0].ID, "retest-one", "仅核对原触发")
	if e != nil {
		t.Fatal(e)
	}
	child, e := s.Task(job.RetestTaskID)
	if e != nil || child.RetestOf == nil || child.RetestOf.TaskID != source.ID || child.Runtime.Agent.ID != findingRetesterID || child.ID == source.ID {
		t.Fatal(child, e)
	}
	if child.Runtime.Provider.ID != source.Runtime.Provider.ID || len(child.Runtime.MCP) != len(source.Runtime.MCP) || len(child.Runtime.Skills) != len(source.Runtime.Skills) {
		t.Fatal("frozen capabilities changed")
	}
	before, _ := s.Task(source.ID)
	if before.Status != "completed" || len(before.Findings) != 1 || before.Findings[0].Verdict != "verified_dynamic" {
		t.Fatal("original mutated", before)
	}
	again, e := s.startFindingRetest(source.ID, source.Findings[0].ID, "retest-one", "仅核对原触发")
	if e != nil || again.RetestTaskID != child.ID {
		t.Fatal(again, e)
	}
	if _, e = s.startFindingRetest(source.ID, source.Findings[0].ID, "retest-one", "different"); e == nil {
		t.Fatal("conflicting receipt accepted")
	}
	if _, e = s.startFindingRetest(source.ID, source.Findings[0].ID, "retest-two", ""); e == nil {
		t.Fatal("duplicate active retest")
	}
	if _, e = s.Action(child.ID, "cancel"); e != nil {
		t.Fatal(e)
	}
	var cancelled FindingRetest
	s.transaction(func(tx *sql.Tx) error {
		var e error
		cancelled, e = get[FindingRetest](tx, "finding_retest", job.ID)
		return e
	})
	if cancelled.Status != "cancelled" {
		t.Fatal("cancel left a permanent active reservation", cancelled)
	}
}
func TestRetestRequiresFreshSeparateEvidenceAndDoesNotDuplicateOriginalFinding(t *testing.T) {
	for _, tc := range []struct {
		name, verdict, outcome string
		stale, same, failed    bool
		want                   string
	}{{"fresh", "reproduced", "exploitable", false, false, false, "reproduced"}, {"fixed", "fixed", "protected", false, false, false, "fixed"}, {"old", "fixed", "protected", true, false, false, "inconclusive"}, {"same", "fixed", "protected", false, true, false, "inconclusive"}, {"tool_failure", "fixed", "protected", false, false, true, "inconclusive"}, {"protected_is_not_exploit", "reproduced", "protected", false, false, false, "inconclusive"}} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			source := confirmedArchiveTask(t, s)
			child := Task{ID: "retest-task", ProjectID: source.ProjectID, Mode: "native", Status: "completed", RetestOf: &RetestReference{source.ID, source.Findings[0].ID, "retest-job"}}
			run := RuntimeRun{ID: "fresh-run", CreatedAt: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}
			code := 0
			if tc.failed {
				code = 1
			}
			child.Commands = []CommandObservation{{ID: "attack", RunID: run.ID, CreatedAt: now(), ExitCode: &code, Output: "本轮实际验证"}, {ID: "control", RunID: run.ID, CreatedAt: now(), ExitCode: &code, Output: "正常对照"}}
			if tc.stale {
				child.Commands[0].RunID = "old-run"
			}
			control := "control"
			if tc.same {
				control = "attack"
			}
			proposed := &RetestConclusion{Verdict: tc.verdict, Outcome: tc.outcome, Comparable: true, EvidenceIDs: []string{"attack"}, ControlEvidenceIDs: []string{control}, Summary: "实际观察"}
			e := s.transaction(func(tx *sql.Tx) error {
				if e := save(tx, "finding_retest", "retest-job", FindingRetest{ID: "retest-job", TaskID: source.ID, FindingID: source.Findings[0].ID, RetestTaskID: child.ID}); e != nil {
					return e
				}
				return s.finishFindingRetestTx(tx, child, run, proposed, nil)
			})
			if e != nil {
				t.Fatal(e)
			}
			var job FindingRetest
			s.transaction(func(tx *sql.Tx) error {
				var e error
				job, e = get[FindingRetest](tx, "finding_retest", "retest-job")
				return e
			})
			if job.Conclusion == nil || job.Conclusion.Verdict != tc.want {
				t.Fatal(job)
			}
			original, _ := s.Task(source.ID)
			if len(original.Findings) != 1 || original.Findings[0].Verdict != "verified_dynamic" {
				t.Fatal("original history overwritten")
			}
			if tc.want != "fixed" && original.Findings[0].Disposition == "fixed" {
				t.Fatal("invalid fixed disposition")
			}
		})
	}
}
