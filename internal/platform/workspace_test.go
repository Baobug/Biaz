package platform

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectUnrestrictedAndEditableScope(t *testing.T) {
	s := testStore(t)
	p, err := s.CreateProject("全范围项目", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !targetInScope("https://any.example.test:8443/api", p.Scope) || targetInScope("file:///etc/passwd", p.Scope) {
		t.Fatal("empty scope must only remove valid HTTP target filtering")
	}
	task, err := s.CreateTask(p.ID, "服务端", "backend", "https://any.example.test/api", "验证")
	if err != nil {
		t.Fatal(err)
	}
	p = executionProject(t, s, p)
	if _, err = s.UpdateProject(p.ID, "已编辑项目", "说明", p.DeviceSerial, []string{"https://restricted.example.test"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Action(task.ID, "start"); err == nil {
		t.Fatal("queued a stale out-of-scope entry after scope changed")
	}
	if _, err = s.UpdateProject(p.ID, p.Name, "", p.DeviceSerial, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceMaterialIsolationAndOwnership(t *testing.T) {
	s := testStore(t)
	a := testProject(t, s)
	b, err := s.CreateProject("项目 B", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	ta := testTask(t, s, a, "backend")
	tb := testTask(t, s, b, "reverse")
	sa := Sample{ID: id("sample"), ProjectID: a.ID, TaskID: ta.ID, Name: "a.apk", CreatedAt: now()}
	if err = s.AddSample(sa); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateTask(b.ID, "跨项目", "reverse", "sample:"+sa.ID, "验证"); err != nil {
		t.Fatal("global sample reuse rejected")
	}
	if _, err = s.CreateIntel(b.ID, ta.ID, "token", "synthetic-secret", "来源"); err == nil {
		t.Fatal("cross-project task accepted")
	}
	if _, err = s.CreateIntel(a.ID, ta.ID, "url", "https://api.baiz.test/a", "a来源"); err != nil {
		t.Fatal(err)
	}
	for _, task := range []Task{ta, tb} {
		if _, err = s.Action(task.ID, "start"); err != nil {
			t.Fatal(err)
		}
	}
	advanceUntil(t, s, func() bool { v, _ := s.Task(tb.ID); return v.Status == "completed" })
	for _, task := range []Task{ta, tb} {
		if _, err = s.CreateKnowledge(task.ID); err != nil {
			t.Fatal(err)
		}
	}
	view, err := s.StateFor(a.ID, ta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Tasks) != 1 || view.Tasks[0].ID != ta.ID || len(view.Samples) != 1 || len(view.Knowledge) != 2 {
		t.Fatal("task-scoped materials lost or mixed", view)
	}
	for _, v := range view.Intelligence {
		if v.ProjectID != a.ID || v.TaskID != ta.ID {
			t.Fatal("foreign intelligence leaked")
		}
	}
	for _, v := range view.TaskCatalog {
		if v.ProjectID != a.ID {
			t.Fatal("foreign task catalog")
		}
	}
	if _, err = s.StateFor(a.ID, tb.ID); err == nil {
		t.Fatal("mismatched context allowed")
	}
	h := testHandler(t, s)
	if r := call(h, "GET", "/api/state?project_id="+a.ID+"&task_id="+tb.ID, ""); r.Code != 403 {
		t.Fatal(r.Code, r.Body)
	}
	file := filepath.Join(s.Root, "retained-synthetic.bin")
	if err = os.WriteFile(file, []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteProject(a.ID); err != nil {
		t.Fatal(err)
	}
	remaining, _ := s.State()
	for _, task := range remaining.Tasks {
		if task.ProjectID == a.ID {
			t.Fatal("deleted project's task remains")
		}
	}
	if len(remaining.Tasks) != 2 || len(remaining.Knowledge) != 2 || len(remaining.Samples) != 1 {
		t.Fatal("project deletion damaged shared catalogs")
	}
	if _, err = os.Stat(file); err != nil {
		t.Fatal("project deletion removed disk material")
	}
}

func TestLegacyUnownedSamplesMigrateWithoutChangingFacts(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	p := testProject(t, s)
	linked := Sample{ID: "old-linked", Name: "linked.apk"}
	pool := Sample{ID: "old-pool", Name: "pool.apk"}
	s.AddSample(linked)
	s.AddSample(pool)
	task, err := s.CreateTask(p.ID, "旧任务", "reverse", "sample:"+linked.ID, "保留入口")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	state, _ := s.State()
	byID := map[string]Sample{}
	for _, v := range state.Samples {
		byID[v.ID] = v
	}
	if byID[linked.ID].ProjectID != "" || byID[pool.ID].ProjectID != "" || len(state.Projects) != 1 {
		t.Fatal("shared samples changed on restart", byID)
	}
	saved, _ := s.Task(task.ID)
	if saved.Entry != task.Entry {
		t.Fatal("migration rewrote task facts")
	}
}

func TestMethodologyDoesNotPromoteLabSimulationToCredentialTheftOrRCE(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "reverse")
	s.Action(task.ID, "start")
	advanceUntil(t, s, func() bool { v, _ := s.Task(task.ID); return v.Status == "completed" })
	final, _ := s.Task(task.ID)
	if len(final.Findings) != 1 || final.Findings[0].Gates[3].Status != "unverified" || !strings.Contains(final.Findings[0].Title, "非 RCE 证明") {
		t.Fatal("lab hypothesis misrepresented")
	}
	for _, text := range []string{"E1", "E4", "task-goal.md", "读取不等于泄露", "App UID", "五闸", "生产可迁移性", "当前仅模拟执行"} {
		if !strings.Contains(final.Report, text) {
			t.Fatal("methodology missing", text)
		}
	}
}

func TestActiveLegacySharedSamplesRemainSharedAcrossRestart(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	a := testProject(t, s)
	b, err := s.CreateProject("B", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	old := Sample{ID: "shared-old", Name: "old.apk"}
	if err = s.AddSample(old); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(root, "samples"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "samples", old.ID+".blob"), []byte("synthetic legacy bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []Project{a, b} {
		task, err := s.CreateTask(p.ID, "历史排队", "reverse", "sample:"+old.ID, "恢复")
		if err != nil {
			t.Fatal(err)
		}
		task.Status = "queued"
		if err = s.transaction(func(tx *sql.Tx) error { return save(tx, "task", task.ID, task) }); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	s, err = Open(root)
	if err != nil {
		t.Fatal("legacy ownership migration blocked startup", err)
	}
	defer s.Close()
	state, _ := s.State()
	owners := map[string]string{}
	for _, sample := range state.Samples {
		owners[sample.ID] = sample.ProjectID
	}
	for _, task := range state.Tasks {
		sampleID := strings.TrimPrefix(task.Entry, "sample:")
		if sampleID != old.ID || owners[sampleID] != "" || len(state.Samples) != 1 {
			t.Fatal("shared input was copied or reassigned", task)
		}
		data, err := os.ReadFile(filepath.Join(root, "samples", sampleID+".blob"))
		if err != nil || string(data) != "synthetic legacy bytes" {
			t.Fatal("copied bytes differ", err)
		}
	}
}
