package platform

import (
	"strings"
	"testing"
)

func TestBothModulesKeepSeparateEvidenceAndGateReport(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	p := testProject(t, s)
	sample := Sample{ID: "synthetic-sample", Name: "demo.apk", Platform: "android", Size: 3, SHA256: strings.Repeat("a", 64), CreatedAt: now()}
	if err = s.AddSample(sample); err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTaskWithOptions(p.ID, "双端协同", "both", "https://api.baiz.test/orders", "两端验证后报告", TaskOptions{ClientEntry: "sample:" + sample.ID})
	if err != nil {
		t.Fatal(err)
	}
	dynamicIDs := map[string]bool{}
	var report Node
	for _, n := range task.Nodes {
		if n.Kind == "dynamic" {
			dynamicIDs[n.ID] = true
		}
		if n.Kind == "report" {
			report = n
		}
	}
	if len(dynamicIDs) != 2 || len(report.DependsOn) != 2 {
		t.Fatal("report not linked to both dynamic paths")
	}
	for _, dep := range report.DependsOn {
		if !dynamicIDs[dep] {
			t.Fatal("report dependency missing dynamic")
		}
	}
	if _, err = s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	advance(t, s, 7)
	first, err := s.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != "running" || len(first.Findings) != 1 || first.Report != "" {
		t.Fatal("report published before both modules verified")
	}
	response := call(testHandler(t, s), "GET", "/api/tasks/"+task.ID+"/report", "")
	if response.Code != 409 {
		t.Fatal("partial both report downloadable")
	}
	if _, err = s.Action(task.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Action(task.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	advance(t, s, 2)
	final, err := s.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != "completed" || final.GraphVersion != 3 || len(final.Nodes) != 9 || len(final.Evidence) != 9 || len(final.Findings) != 2 {
		t.Fatalf("incomplete both execution: status=%s nodes=%d evidence=%d findings=%d graph=%d", final.Status, len(final.Nodes), len(final.Evidence), len(final.Findings), final.GraphVersion)
	}
	if final.Findings[0].ID != first.Findings[0].ID {
		t.Fatal("completed backend finding replaced after resume")
	}
	evidenceByID := map[string]Evidence{}
	seenNodes := map[string]bool{}
	counts := map[string]int{}
	for _, ev := range final.Evidence {
		if _, ok := evidenceByID[ev.ID]; ok {
			t.Fatal("duplicate evidence id")
		}
		evidenceByID[ev.ID] = ev
		counts[ev.Module]++
		if !strings.Contains(final.Report, ev.ID) {
			t.Fatal("report lacks evidence", ev.ID)
		}
	}
	if counts["backend"] != 4 || counts["reverse"] != 4 || counts[""] != 1 {
		t.Fatal("module evidence namespace mismatch", counts)
	}
	for _, n := range final.Nodes {
		if seenNodes[n.ID] {
			t.Fatal("duplicate node id")
		}
		seenNodes[n.ID] = true
		if n.Status != "completed" {
			t.Fatal("unfinished node")
		}
		if n.Kind == "analysis" {
			if len(n.DependsOn) != 1 || !strings.Contains(n.DependsOn[0], "_"+n.Module+"_branch") {
				t.Fatal("replan crossed module dependency", n)
			}
		}
	}
	for _, finding := range final.Findings {
		if finding.Module == "" || finding.Verdict != "verified_simulation" {
			t.Fatal("missing module/verdict")
		}
		for _, evID := range finding.EvidenceIDs {
			ev, ok := evidenceByID[evID]
			if !ok || ev.Module != finding.Module {
				t.Fatal("finding crossed module evidence")
			}
		}
	}
	if !strings.Contains(final.Report, "服务端") || !strings.Contains(final.Report, "客户端") || !strings.Contains(final.Report, "sample:"+sample.ID) {
		t.Fatal("combined report missing module or entry")
	}
	state, err := s.State()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Intelligence) != 4 {
		t.Fatal("intelligence collision", len(state.Intelligence))
	}
	hasSample := false
	for _, intel := range state.Intelligence {
		if intel.Type == "sample" && intel.Value == "sample:"+sample.ID {
			hasSample = true
		}
		if intel.Type == "token" && (intel.Masked || !intel.Encrypted || intel.Value == "") {
			t.Fatal("original token unavailable or not encrypted")
		}
	}
	if !hasSample {
		t.Fatal("client intel used backend entry")
	}
	knowledge, err := s.CreateKnowledge(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if knowledge.Topic != "双端协同验证" {
		t.Fatal("knowledge omitted client module")
	}
	for _, ev := range final.Evidence {
		if strings.HasSuffix(ev.ID, "_evidence_dynamic") && !strings.Contains(knowledge.Content, ev.ID) {
			t.Fatal("knowledge missing dynamic source", ev.ID)
		}
	}
}
func TestBothClientEntryValidationAndDefault(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	for _, options := range []TaskOptions{{ClientEntry: "https://evil.baiz.test/app"}, {ClientEntry: "https://api.baiz.test@evil.test/app"}, {ClientEntry: "sample:missing"}} {
		if _, err := s.CreateTaskWithOptions(p.ID, "双端", "both", "https://api.baiz.test/orders", "验证", options); err == nil {
			t.Fatal("unauthorized/missing client entry accepted", options.ClientEntry)
		}
	}
	if _, err := s.CreateTaskWithOptions(p.ID, "双端", "both", "sample:missing", "验证", TaskOptions{}); err == nil {
		t.Fatal("both server accepted sample")
	}
	if _, err := s.CreateTaskWithOptions(p.ID, "单端", "backend", "https://api.baiz.test/orders", "验证", TaskOptions{ClientEntry: "https://api.baiz.test/app"}); err == nil {
		t.Fatal("single module silently accepted client entry")
	}
	task, err := s.CreateTaskWithOptions(p.ID, "双端", "both", "https://api.baiz.test/orders", "验证", TaskOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if task.ClientEntry != "" || moduleEntry(task, "reverse") != task.Entry {
		t.Fatal("default client entry not inherited")
	}
}
func TestSingleModuleNeverExecutesOtherPathAndKeepsIDs(t *testing.T) {
	for _, module := range []string{"backend", "reverse"} {
		t.Run(module, func(t *testing.T) {
			s := testStore(t)
			p := testProject(t, s)
			task := testTask(t, s, p, module)
			if _, err := s.Action(task.ID, "start"); err != nil {
				t.Fatal(err)
			}
			advance(t, s, 5)
			final, err := s.Task(task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(final.Findings) != 1 || final.Findings[0].Module != module || final.Findings[0].ID != task.ID+"_finding" {
				t.Fatal("single module identity changed")
			}
			for _, n := range final.Nodes {
				if n.Kind != "report" && n.Module != module {
					t.Fatal("unselected module ran")
				}
			}
			for _, ev := range final.Evidence {
				if ev.Module != "" && ev.Module != module {
					t.Fatal("unselected module produced evidence")
				}
				if !strings.HasPrefix(ev.ID, task.ID+"_evidence_") {
					t.Fatal("legacy evidence ID changed", ev.ID)
				}
			}
		})
	}
}

func TestLegacySingleModuleOutputLabels(t *testing.T) {
	for _, module := range []string{"backend", "reverse"} {
		t.Run(module, func(t *testing.T) {
			task := newTask("p", "legacy", module, "https://api.baiz.test", "test", "legacy-"+module)
			task.Evidence = []Evidence{{ID: task.ID + "_evidence_dynamic", Kind: "simulation"}}
			task.Findings = []Finding{{ID: task.ID + "_finding", Title: "合成发现", Verdict: "verified_simulation", EvidenceIDs: []string{task.Evidence[0].ID}}}
			report := makeReport(task)
			knowledge := knowledgeForTask(task)
			if !strings.Contains(report, moduleName(module)+" · 合成发现") || !strings.Contains(knowledge.Content, moduleName(module)+"："+task.Evidence[0].ID) {
				t.Fatal("legacy output mislabeled as combined modules")
			}
		})
	}
}
