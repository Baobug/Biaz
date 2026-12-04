package platform

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestReportReconcilesStoredAttemptWithoutChangingCandidate(t *testing.T) {
	s := testStore(t)
	zero := 0
	task := Task{ID: "task-a", ProjectID: "project", Mode: "native",
		Commands: []CommandObservation{
			{ID: "observed", RunID: "run-a", ExitCode: &zero, CreatedAt: "2026-01-01T10:00:01Z"},
			{ID: "wrong-run", RunID: "run-b", ExitCode: &zero, CreatedAt: "2026-01-01T10:00:01Z"},
		},
		Validation: &ValidationStage{Candidates: []ValidationCandidate{
			{FindingID: "f", Status: "reproduced", AttemptID: "attempt-a", Detail: "已有观察", EvidenceIDs: []string{"typo"}},
		}},
		ValidationAttempts: []ValidationAttempt{{ID: "attempt-a", FindingID: "f", RunID: "run-a", Status: "reproduced",
			StartedAt: "2026-01-01T10:00:00Z", CompletedAt: "2026-01-01T10:01:00Z",
			EvidenceIDs: []string{"observed", "in-scope", "wrong-run", "foreign", "other-attempt"}}},
	}
	before, _ := json.Marshal(task)
	err := s.transaction(func(tx *sql.Tx) error {
		for id, owner := range map[string][2]string{"in-scope": {"project", "attempt-a"}, "foreign": {"other-project", "attempt-a"}, "other-attempt": {"project", "attempt-b"}} {
			if err := save(tx, "probe_event", id, ProbeEvent{ID: id, TaskID: "task-a", ProjectID: owner[0], RunID: "run-a", AttemptID: owner[1], CreatedAt: "2026-01-01T10:00:01Z"}); err != nil {
				return err
			}
		}
		first, err := reconcileReportPending(tx, task, nil)
		if err != nil {
			return err
		}
		if len(first) != 1 || first[0].Status != "reproduced" || !slices.Equal(first[0].EvidenceIDs, []string{"observed", "in-scope"}) {
			t.Fatalf("reconciliation = %#v", first)
		}
		for _, want := range []string{"已有观察", "attempt-a", "typo", "foreign", "other-attempt", "wrong-run"} {
			if !strings.Contains(first[0].Detail, want) {
				t.Errorf("missing %q in %q", want, first[0].Detail)
			}
		}
		second, err := reconcileReportPending(tx, task, nil)
		if err != nil {
			return err
		}
		a, _ := json.Marshal(first)
		b, _ := json.Marshal(second)
		if string(a) != string(b) {
			t.Fatal("repeated report reconciliation changed output")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(task)
	if string(after) != string(before) {
		t.Fatal("report changed the task")
	}
}

func TestReportKeepsAmbiguousHistoryAndEvidencedOrphansSeparate(t *testing.T) {
	s := testStore(t)
	zero := 0
	task := Task{ID: "task-a", ProjectID: "project", Mode: "native",
		Commands: []CommandObservation{{ID: "cmd", RunID: "run", ExitCode: &zero, CreatedAt: "2026-01-01T10:00:01Z"}},
		Validation: &ValidationStage{Candidates: []ValidationCandidate{
			{FindingID: "ambiguous", Status: "unverified"},
			{FindingID: "old-negative", SourceIDs: []string{"merged-negative"}, Status: "not_reproduced"},
		}},
		ValidationAttempts: []ValidationAttempt{
			{ID: "a", FindingID: "ambiguous", RunID: "run", Status: "unverified", EvidenceIDs: []string{"cmd"}},
			{ID: "b", FindingID: "ambiguous", RunID: "run", Status: "unverified", EvidenceIDs: []string{"cmd"}},
		},
		Findings: []Finding{
			{ID: "orphan", Verdict: "unverified", EvidenceIDs: []string{"cmd"}},
			{ID: "absent", Verdict: "unverified", EvidenceIDs: []string{"unknown"}},
			{ID: "merged-negative", Verdict: "unverified", EvidenceIDs: []string{"cmd"}},
			{ID: "fixed", Verdict: "unverified", Disposition: "fixed", EvidenceIDs: []string{"cmd"}},
		},
	}
	err := s.transaction(func(tx *sql.Tx) error {
		got, err := reconcileReportPending(tx, task, nil)
		if err != nil {
			return err
		}
		if len(got) != 2 || got[0].ID != "ambiguous" || len(got[0].EvidenceIDs) != 0 || !strings.Contains(got[0].Detail, "多") {
			t.Fatalf("ambiguous attempts or retired candidates mishandled: %#v", got)
		}
		if got[1].ID != "orphan" || got[1].Status != "unverified" || !slices.Equal(got[1].EvidenceIDs, []string{"cmd"}) {
			t.Fatalf("lost orphan observation: %+v", got[1])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReportSelectsUniqueHistoryAndRespectsAttemptTime(t *testing.T) {
	s := testStore(t)
	task := Task{ID: "task", ProjectID: "project",
		Validation: &ValidationStage{Candidates: []ValidationCandidate{
			{FindingID: "f", Status: "reproduced"},
			{FindingID: "retry", Status: "pending"},
			{FindingID: "source", SourceID: "source", SourceKind: "finding", Status: "pending"},
		}},
		Evidence: []Evidence{{ID: "model-summary", Kind: "native"}},
		Findings: []Finding{{ID: "source", EvidenceIDs: []string{"flow", "model-summary"}}},
		ValidationAttempts: []ValidationAttempt{
			{ID: "one", FindingID: "f", Status: "reproduced", RunID: "run", StartedAt: "2026-01-01T10:00:00.01Z", CompletedAt: "2026-01-01T10:00:00.15Z", EvidenceIDs: []string{"flow", "before", "after", "other-task"}},
			{ID: "stale", FindingID: "retry", Status: "blocked", RunID: "run", StartedAt: "2026-01-01T10:00:00Z", EvidenceIDs: []string{"flow"}},
		},
	}
	err := s.transaction(func(tx *sql.Tx) error {
		for id, owner := range map[string][2]string{
			"before": {"task", "2026-01-01T10:00:00Z"}, "flow": {"task", "2026-01-01T10:00:00.1Z"},
			"after": {"task", "2026-01-01T10:00:00.2Z"}, "other-task": {"other", "2026-01-01T10:00:00.1Z"},
		} {
			_, err := tx.Exec("INSERT INTO traffic VALUES(?, 'project', ?, 'run', ?, 'GET','test','https://test/','/',200,'completed','text/plain','{}','fixture')", id, owner[0], owner[1])
			if err != nil {
				return err
			}
		}
		got, err := reconcileReportPending(tx, task, nil)
		if err != nil {
			return err
		}
		if len(got) != 3 || !slices.Equal(got[0].EvidenceIDs, []string{"flow"}) || !strings.Contains(got[0].Detail, "宿主尝试 one") {
			t.Fatalf("attempt-bound recovery = %#v", got)
		}
		if len(got[1].EvidenceIDs) != 0 || got[1].Status != "pending" {
			t.Fatalf("reopened candidate inherited old attempt: %#v", got[1])
		}
		if !slices.Equal(got[2].EvidenceIDs, []string{"flow"}) || !strings.Contains(got[2].Detail, "已从原发现 source") || !strings.Contains(got[2].Detail, "已登记任务材料") {
			t.Fatalf("source observations and secondary material = %#v", got[2])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
