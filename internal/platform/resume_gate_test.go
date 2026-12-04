package platform

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"baiz/internal/agent"
)

func usesFixture() []CapabilityUse {
	return []CapabilityUse{
		{Kind: "agent", Source: "native_agent", RunID: "run_old", ThreadID: "th1", Name: "mobile-reverse", CapabilityID: "mobile-reverse", Status: "failed"},
		{Kind: "agent", Source: "native_agent", RunID: "run_old", ThreadID: "th2", Name: "mobile-secrets / 秘密排查", CapabilityID: "", Status: "running"},
		{Kind: "tool", Source: "native_agent", RunID: "run_old", ThreadID: "th3", Name: "shell", Status: "completed"},
	}
}

func TestUnfinishedSubagents(t *testing.T) {
	runStatus := map[string]string{"run_old": "failed", "run_cur": "running"}

	cases := []struct {
		name    string
		uses    []CapabilityUse
		current string
		want    []string
	}{
		{
			name:    "无失败子Agent-放行",
			uses:    []CapabilityUse{{Kind: "agent", Source: "native_agent", RunID: "run_ok", ThreadID: "th1", Name: "mobile-reverse", Status: "completed"}},
			current: "run_cur",
			want:    []string{},
		},
		{
			name:    "失败未重派-触发",
			uses:    usesFixture(),
			current: "run_cur",
			want:    []string{"mobile-reverse", "mobile-secrets"},
		},
		{
			name: "当前run已重派成功-放行",
			uses: append(usesFixture(),
				CapabilityUse{Kind: "agent", Source: "native_agent", RunID: "run_cur", ThreadID: "th9", Name: "mobile-reverse", CapabilityID: "mobile-reverse", Status: "completed"},
				CapabilityUse{Kind: "agent", Source: "native_agent", RunID: "run_cur", ThreadID: "th8", Name: "mobile-secrets", CapabilityID: "", Status: "completed"},
			),
			current: "run_cur",
			want:    []string{},
		},
		{
			name:    "已完成的历史use不算未完成",
			uses:    []CapabilityUse{{Kind: "agent", Source: "native_agent", RunID: "run_old", ThreadID: "th1", Name: "mobile-reverse", CapabilityID: "mobile-reverse", Status: "completed"}},
			current: "run_cur",
			want:    []string{},
		},
		{
			name: "同名去重",
			uses: append(usesFixture(),
				CapabilityUse{Kind: "agent", Source: "native_agent", RunID: "run_old2", ThreadID: "th5", Name: "mobile-reverse", CapabilityID: "mobile-reverse", Status: "failed"},
			),
			current: "run_cur",
			want:    []string{"mobile-reverse", "mobile-secrets"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := subagentNames(unfinishedSubagents(tc.uses, runStatus, tc.current))
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestResumeGateSection(t *testing.T) {
	pending := unfinishedSubagents(usesFixture(), map[string]string{"run_old": "failed"}, "run_cur")
	sec := resumeGateSection(pending, "模型服务连接失败")
	for _, want := range []string{"## 断点续跑（平台注入）", "mobile-reverse", "mobile-secrets", "resume_note", "模型服务连接失败"} {
		if !strings.Contains(sec, want) {
			t.Fatalf("section missing %q:\n%s", want, sec)
		}
	}
}

func TestPendingSubagentPromptNamesRolesAndHostCheck(t *testing.T) {
	pending := unfinishedSubagents(usesFixture(), map[string]string{"run_old": "failed"}, "")
	prompt := pendingSubagentPrompt(pending, "invalid or duplicate tool call")
	for _, want := range []string{"断点续跑（平台注入）", "mobile-reverse", "mobile-secrets", "resume_note", "判为失败", "invalid or duplicate tool call"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if pendingSubagentPrompt(nil, "x") != "" {
		t.Fatal("no pending workers must not add a resume section")
	}
}

func TestPausedAndCurrentRunCannotHideFailedWorkers(t *testing.T) {
	for _, status := range []string{"paused", "cancelled", "failed", "interrupted"} {
		if got := unfinishedSubagents(usesFixture(), map[string]string{"run_old": status}, "next"); len(got) != 2 {
			t.Fatal("incomplete workers lost", status, got)
		}
	}
	if got := unfinishedSubagents(usesFixture(), map[string]string{"run_old": "running"}, "run_old"); len(got) != 2 {
		t.Fatal("root can finish while its own workers failed", got)
	}
	uses := []CapabilityUse{
		{Kind: "agent", Source: "native_agent", RunID: "paused", ThreadID: "first", Name: "子 Agent（角色未上报）", Status: "failed"},
		{Kind: "agent", Source: "native_agent", RunID: "retry", ThreadID: "second", Name: "子 Agent（角色未上报）", Status: "completed"},
	}
	if got := unfinishedSubagents(uses, map[string]string{"paused": "paused", "retry": "running"}, "retry"); len(got) != 1 || got[0].ThreadID != "first" {
		t.Fatal("another unnamed worker falsely satisfied the failed one", got)
	}
}

func TestCurrentRunFailedWorkerCarriesOverToBoundedRetry(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	attempts := 0
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		attempts++
		if attempts == 1 {
			if err := cb.Subagent(agent.SubagentEvent{Kind: "started", ThreadID: "child", Role: "expert"}); err != nil {
				return "", err
			}
			if err := cb.Subagent(agent.SubagentEvent{Kind: "turn", ThreadID: "child", Status: "failed"}); err != nil {
				return "", err
			}
		}
		return `{"summary":"未处理失败专家","steps":[],"dynamic_validation":{"status":"blocked","detail":"缺少分析"},"findings":[]}`, nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		rt.tick(context.Background())
		waitRuntime(t, rt)
	}
	after, _ := s.Task(task.ID)
	if attempts != 2 || after.Status != "failed" || after.Report != "" {
		t.Fatal("current failure disappeared during retry", attempts, after.Status)
	}
}

func TestSubagentBaseName(t *testing.T) {
	if got := subagentBaseName("mobile-secrets / 秘密排查"); got != "mobile-secrets" {
		t.Fatalf("got %q", got)
	}
	if got := subagentBaseName("mobile-reverse"); got != "mobile-reverse" {
		t.Fatalf("got %q", got)
	}
}

func TestResumeInjectionDoesNotReopenResolvedHistoricalRoles(t *testing.T) {
	uses := usesFixture()[:1]
	uses = append(uses, CapabilityUse{Kind: "agent", Source: "native_agent", RunID: "retry", ThreadID: "retried", CapabilityID: "mobile-reverse", Name: "mobile-reverse", Status: "completed"})
	if got := unfinishedSubagents(uses, map[string]string{"run_old": "failed", "retry": "completed"}, ""); len(got) != 0 {
		t.Fatal("resolved role was injected again", got)
	}
	if got := unfinishedSubagents(uses, map[string]string{"run_old": "failed", "retry": "completed"}, "next_run"); len(got) != 0 {
		t.Fatal("completion gate disagrees with resume injection", got)
	}
	uses = append(uses, CapabilityUse{Kind: "agent", Source: "native_agent", RunID: "later_failure", ThreadID: "th1", CapabilityID: "mobile-reverse", Name: "mobile-reverse", Status: "running"})
	if got := unfinishedSubagents(uses, map[string]string{"run_old": "failed", "retry": "completed", "later_failure": "interrupted"}, ""); len(got) != 1 || got[0].RunID != "later_failure" {
		t.Fatal("an older success hid a later interruption", got)
	}
}

func TestResumeGateRetriesOnceAndPersistsFailureAcrossTaskRunAndRole(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	mutateTask(t, s, task.ID, func(task *Task) {
		task.Runtime.Agent = RuntimeItem{ID: "lead", Name: "主 Agent"}
	})
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	attempts := 0
	prompts := []string{}
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		attempts++
		prompts = append(prompts, spec.Prompt)
		if err := cb.Thread("root"); err != nil {
			return "", err
		}
		if attempts == 1 {
			if err := cb.Subagent(agent.SubagentEvent{Kind: "started", ThreadID: "child", ParentThreadID: "root", Role: "expert"}); err != nil {
				return "", err
			}
			return "", errors.New("synthetic interruption")
		}
		return `{"summary":"未重新派发","steps":[],"dynamic_validation":{"status":"blocked","detail":"未验证"},"findings":[]}`, nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	if _, err := s.Action(task.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rt.tick(context.Background())
		waitRuntime(t, rt)
	}
	after, _ := s.Task(task.ID)
	if attempts != 3 || after.Status != "failed" {
		t.Fatal("retry limit not enforced", attempts, after.Status)
	}
	if len(prompts) != 3 || strings.Contains(prompts[0], "断点续跑（平台注入）") {
		t.Fatal("first run wrongly claimed a resume", len(prompts))
	}
	for _, i := range []int{1, 2} {
		if !strings.Contains(prompts[i], "断点续跑（平台注入）") || !strings.Contains(prompts[i], "resume_note") || !strings.Contains(prompts[i], "expert") {
			t.Fatalf("resume prompt %d lost the re-dispatch gate:\n%s", i, prompts[i])
		}
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		q, err := get[QueueEntry](tx, moduleQueueKind, task.ID+"_backend")
		if err != nil {
			return err
		}
		if q.Status != "failed" || q.AutoResumeCount != 1 {
			t.Fatal(q)
		}
		runs, err := list[RuntimeRun](tx, "runtime_run")
		if err != nil {
			return err
		}
		found := false
		for _, run := range runs {
			if strings.Contains(run.Error, "断点续跑保护") {
				found = true
				if run.Status != "failed" {
					t.Fatal("history reports false completion", run)
				}
				for _, use := range after.CapabilityUses {
					if use.ID == "role_"+run.ID && use.Status != "failed" {
						t.Fatal("role reports false completion", use)
					}
				}
			}
		}
		if !found {
			t.Fatal("missing failure reason")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
