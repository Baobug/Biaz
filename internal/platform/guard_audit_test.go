package platform

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func writeGuardAudit(t *testing.T, s *Store, task Task, queueID string, entries ...guardAuditEntry) {
	t.Helper()
	path := filepath.Join(s.Root, "guard", task.ProjectID, task.ID, queueID+".jsonl")
	for _, entry := range entries {
		raw, e := json.Marshal(entry)
		if e != nil {
			t.Fatal(e)
		}
		if e = appendGuardLine(path, raw); e != nil {
			t.Fatal(e)
		}
	}
}

func TestGuardAuditFiltersByProjectTaskAndResult(t *testing.T) {
	s := testStore(t)
	p1 := testProject(t, s)
	p2, e := s.CreateProject("合成项目 B", "test", []string{"https://api.baiz.test"})
	if e != nil {
		t.Fatal(e)
	}
	t1 := testTask(t, s, p1, "backend")
	t2 := testTask(t, s, p2, "backend")
	writeGuardAudit(t, s, t1, "queue-1",
		guardAuditEntry{Time: "2026-10-20T10:00:00Z", Kind: "command", Command: "curl -X DELETE https://api.baiz.test/users/1", Category: "delete_method", Rule: "http_delete", Reason: "删除请求方法", Allowed: false},
		guardAuditEntry{Time: "2026-10-20T10:02:00Z", Kind: "command", Command: "curl https://api.baiz.test/users/1/remove", Category: "delete_endpoint", Rule: "delete_endpoint_review", Reason: "单个自有资源", Allowed: true, Reviewed: true, JudgeReason: "允许最小验证"},
	)
	writeGuardAudit(t, s, t2, "queue-2",
		guardAuditEntry{Time: "2026-10-20T10:01:00Z", Kind: "command", Command: "rm -rf build", Category: "destructive_file", Rule: "file_delete", Reason: "删除工作区文件", Allowed: false},
	)
	writeGuardAudit(t, s, t1, "queue-3")

	all, e := s.GuardAudit("", "", "", 100, 0)
	if e != nil {
		t.Fatal(e)
	}
	if all.Requests != 3 || all.Blocked != 2 || all.Reviewed != 1 || all.Total != 3 || len(all.Entries) != 3 {
		t.Fatalf("unexpected all totals: %+v", all)
	}
	if all.Entries[0].TaskID != t1.ID || all.Entries[0].Time != "2026-10-20T10:02:00Z" || all.Entries[1].TaskID != t2.ID || all.Entries[2].Time != "2026-10-20T10:00:00Z" {
		t.Fatalf("entries are not newest first: %+v", all.Entries)
	}
	if all.Entries[0].ProjectName != p1.Name || all.Entries[0].TaskName != t1.Name || all.Entries[0].QueueID != "queue-1" {
		t.Fatalf("missing project/task context: %+v", all.Entries[0])
	}

	project, e := s.GuardAudit(p1.ID, "", "", 100, 0)
	if e != nil {
		t.Fatal(e)
	}
	if project.Requests != 2 || project.Blocked != 1 || project.Reviewed != 1 || len(project.Entries) != 2 {
		t.Fatalf("unexpected project totals: %+v", project)
	}
	if project.Entries[0].TaskID != t1.ID || project.Entries[1].TaskID != t1.ID {
		t.Fatalf("project filter leaked another project: %+v", project.Entries)
	}

	blocked, e := s.GuardAudit("", "", "blocked", 100, 0)
	if e != nil {
		t.Fatal(e)
	}
	if blocked.Total != 2 || blocked.Requests != 3 || blocked.Blocked != 2 || blocked.Reviewed != 1 {
		t.Fatalf("unexpected blocked totals: %+v", blocked)
	}
	for _, entry := range blocked.Entries {
		if entry.Allowed {
			t.Fatalf("blocked filter returned an allowed entry: %+v", entry)
		}
	}

	reviewed, e := s.GuardAudit(p1.ID, "", "reviewed", 100, 0)
	if e != nil {
		t.Fatal(e)
	}
	if reviewed.Total != 1 || !reviewed.Entries[0].Allowed || !reviewed.Entries[0].Reviewed {
		t.Fatalf("unexpected reviewed result: %+v", reviewed)
	}

	page, e := s.GuardAudit("", "", "", 1, 1)
	if e != nil {
		t.Fatal(e)
	}
	if page.Total != 3 || page.Offset != 1 || len(page.Entries) != 1 || page.Entries[0].TaskID != t2.ID {
		t.Fatalf("unexpected page: %+v", page)
	}

	taskScoped, e := s.GuardAudit("", t2.ID, "", 100, 0)
	if e != nil {
		t.Fatal(e)
	}
	if taskScoped.Total != 1 || taskScoped.Entries[0].ProjectID != p2.ID {
		t.Fatalf("unexpected task scope: %+v", taskScoped)
	}
}

func TestGuardAuditHTTPValidation(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	other, e := s.CreateProject("其他项目", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	h, e := NewHandler(s, t.TempDir(), "127.0.0.1:39190")
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/api/guard/audit", 200},
		{"/api/guard/audit?project_id=" + p.ID + "&result=blocked", 200},
		{"/api/guard/audit?project_id=missing", 404},
		{"/api/guard/audit?project_id=" + other.ID + "&task_id=" + task.ID, 404},
		{"/api/guard/audit?result=bogus", 400},
		{"/api/guard/audit?limit=0", 400},
		{"/api/guard/audit?offset=-1", 400},
	} {
		response := call(h, "GET", tc.path, "")
		if response.Code != tc.status {
			t.Fatalf("%s: status = %d, want %d (%s)", tc.path, response.Code, tc.status, response.Body.String())
		}
		if tc.status == 200 {
			var value GuardAuditState
			if e := json.NewDecoder(response.Body).Decode(&value); e != nil {
				t.Fatal(e)
			}
			if value.Entries == nil {
				t.Fatalf("%s: entries must be an empty array, got %s", tc.path, response.Body.String())
			}
		}
	}
}
