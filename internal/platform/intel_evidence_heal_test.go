package platform

import (
	"database/sql"
	"strings"
	"testing"

	"baiz/internal/research"
)

func TestIntelResearchEvidenceHealsInsteadOfRejecting(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "reverse")
	mutateTask(t, s, task.ID, func(task *Task) {
		task.Evidence = []Evidence{{ID: "evidence_real", Kind: "report_index", Title: "登记"}}
		task.Commands = []CommandObservation{{ID: "command-real", ItemID: "call_00_real", Command: "frida -U com.test"}}
	})
	if err := s.transaction(func(tx *sql.Tx) error {
		return save(tx, "probe_event", "probe_event_real", ProbeEvent{ID: "probe_event_real", TaskID: task.ID, ProjectID: p.ID, Kind: "jsapi_callback", Status: "matched"})
	}); err != nil {
		t.Fatal(err)
	}
	item, err := s.CreateIntelRecord(IntelInput{
		ProjectID: p.ID, TaskID: task.ID, Type: "weakness", Value: "深链可装入攻击者页", Source: "静态审计",
		Research: &research.Record{Kind: "weak_signal", Truth: research.Unknown, EvidenceIDs: []string{
			"evidence_real", "command-real", "call_00_real", "probe_event_real",
			"command_from_other_task", "evidence_ghost",
		}},
	})
	if err != nil {
		t.Fatal("unknown evidence reference rejected the record:", err)
	}
	if item.Research == nil {
		t.Fatal(item)
	}
	got := map[string]bool{}
	for _, ref := range item.Research.EvidenceIDs {
		got[ref] = true
	}
	for _, want := range []string{"evidence_real", "command-real", "call_00_real", "probe_event_real"} {
		if !got[want] {
			t.Fatal("dropped valid reference", want, item.Research.EvidenceIDs)
		}
	}
	if got["command_from_other_task"] || got["evidence_ghost"] {
		t.Fatal("unknown reference kept", item.Research.EvidenceIDs)
	}
	if !strings.Contains(item.Notes, "宿主证据自愈") || !strings.Contains(item.Notes, "command_from_other_task") {
		t.Fatal(item.Notes)
	}
}
