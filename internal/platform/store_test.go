package platform

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func testProject(t *testing.T, s *Store) Project {
	t.Helper()
	p, e := s.CreateProject("合成项目", "test", []string{"https://api.baiz.test"})
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func testTask(t *testing.T, s *Store, p Project, module string) Task {
	t.Helper()
	task, e := s.CreateTask(p.ID, "模拟测试", module, "https://api.baiz.test/orders", "生成证据闭环")
	if e != nil {
		t.Fatal(e)
	}
	return task
}
func TestScopeBoundaries(t *testing.T) {
	tests := []struct {
		entry, scope string
		ok           bool
	}{
		{"https://api.baiz.test/orders", "https://api.baiz.test", true},
		{"https://api.baiz.test.evil.test/orders", "https://api.baiz.test", false},
		{"https://api.baiz.test@evil.test/orders", "https://api.baiz.test", false},
		{"https://api.baiz.test:8443/orders", "https://api.baiz.test", false},
		{"http://api.baiz.test/orders", "https://api.baiz.test", false},
		{"https://api.baiz.test/orders", "https://api.baiz.test/order", false},
		{"https://api.baiz.test/orders/a", "https://api.baiz.test/orders", true},
		{"https://api.baiz.test/orders/../admin", "https://api.baiz.test/orders", false},
		{"https://api.baiz.test/orders/%2e%2e/admin", "https://api.baiz.test/orders", false},
		{"https://api.baiz.test/orders%2f..%2fadmin", "https://api.baiz.test/orders", false},
		{"https://foo.baiz.test:8443/a", "*.baiz.test", true},
		{"https://baiz.test/a", "*.baiz.test", false},
		{"https://evilbaiz.test/a", "*.baiz.test", false},
		{"https://api.baiz.test:8443/orders", "api.baiz.test", true},
		{"https://[::1]:8443/orders", "https://[::1]:8443", true},
	}
	for _, tt := range tests {
		t.Run(tt.entry+"_"+tt.scope, func(t *testing.T) {
			if got := targetInScope(tt.entry, []string{tt.scope}); got != tt.ok {
				t.Fatalf("in scope=%v want %v", got, tt.ok)
			}
		})
	}
}
func TestTaskCancellationRecoveryAndOutputs(t *testing.T) {
	for _, module := range []string{"backend", "reverse"} {
		t.Run(module, func(t *testing.T) {
			root := t.TempDir()
			s, e := Open(root)
			if e != nil {
				t.Fatal(e)
			}
			defer func() { s.Close() }()
			p := testProject(t, s)
			task := testTask(t, s, p, module)
			if _, e = s.Action(task.ID, "resume"); e == nil {
				t.Fatal("draft resumed")
			}
			if _, e = s.CreateKnowledge(task.ID); e == nil {
				t.Fatal("draft published")
			}
			if _, e = s.Action(task.ID, "start"); e != nil {
				t.Fatal(e)
			}
			if e = s.Advance(); e != nil {
				t.Fatal(e)
			}
			discovered, _ := s.Task(task.ID)
			if discovered.GraphVersion != 2 || len(discovered.Evidence) != 1 {
				t.Fatalf("replan failed: %+v", discovered)
			}
			if _, e = s.Action(task.ID, "cancel"); e != nil {
				t.Fatal(e)
			}
			if e = s.Advance(); e != nil {
				t.Fatal(e)
			}
			cancelled, _ := s.Task(task.ID)
			if len(cancelled.Evidence) != 1 || cancelled.Status != "cancelled" {
				t.Fatal("cancelled task advanced")
			}
			if _, e = s.Action(task.ID, "resume"); e != nil {
				t.Fatal(e)
			}
			if e = s.Close(); e != nil {
				t.Fatal(e)
			}
			s, e = Open(root)
			if e != nil {
				t.Fatal(e)
			}
			for i := 0; i < 8; i++ {
				if e = s.Advance(); e != nil {
					t.Fatal(e)
				}
			}
			final, e := s.Task(task.ID)
			if e != nil {
				t.Fatal(e)
			}
			if final.Status != "completed" || final.GraphVersion != 2 || len(final.Nodes) != 5 || len(final.Evidence) != 5 || len(final.Findings) != 1 {
				t.Fatalf("invalid final facts: %+v", final)
			}
			if final.Evidence[0].ID != discovered.Evidence[0].ID {
				t.Fatal("discovery replaced after recovery")
			}
			seen := map[string]bool{}
			dynamic := false
			recovery := false
			for _, n := range final.Nodes {
				if n.Status != "completed" {
					t.Fatal("incomplete node")
				}
				if n.Kind == "dynamic" {
					dynamic = true
				}
			}
			for _, ev := range final.Events {
				if ev.Kind == "recovery" {
					recovery = true
				}
			}
			for _, ev := range final.Evidence {
				if seen[ev.ID] {
					t.Fatal("duplicate evidence")
				}
				seen[ev.ID] = true
				if !strings.Contains(final.Report, ev.ID) {
					t.Fatal("report missing evidence reference", ev.ID)
				}
			}
			if !dynamic || !recovery || final.Findings[0].Verdict != "verified_simulation" || !strings.Contains(final.Report, "模拟执行；不证明真实目标存在漏洞") {
				t.Fatal("missing simulation/verifiability boundaries")
			}
			if _, e = s.Action(task.ID, "resume"); e == nil {
				t.Fatal("completed task resumed")
			}
			knowledge, e := s.CreateKnowledge(task.ID)
			if e != nil {
				t.Fatal(e)
			}
			same, e := s.CreateKnowledge(task.ID)
			if e != nil || knowledge.ID != same.ID {
				t.Fatal("knowledge duplicated")
			}
			published, e := s.Publish(knowledge.ID)
			if e != nil || published.ID != knowledge.ID {
				t.Fatal("publish failed", e)
			}
			answer, e := s.FollowUp(task.ID, "哪些限制？")
			if e != nil || !strings.Contains(answer.Messages[len(answer.Messages)-1].Content, "模拟助手") {
				t.Fatal("follow-up unmarked", e)
			}
			state, e := s.State()
			if e != nil || len(state.Intelligence) != 2 {
				t.Fatal("intelligence duplicates", e)
			}
		})
	}
}
func TestSecretsEncryptedAndProjectBound(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	other := testProject(t, s)
	task := testTask(t, s, p, "backend")
	raw := "synthetic-not-a-real-secret-c616"
	if _, e := s.CreateIntel(other.ID, task.ID, "credential", raw, "test"); e == nil {
		t.Fatal("cross project task accepted")
	}
	first, e := s.CreateIntel(p.ID, task.ID, "credential", raw, "source "+raw)
	if e != nil {
		t.Fatal(e)
	}
	second, e := s.CreateIntel(p.ID, task.ID, "credential", raw, "test")
	if e != nil {
		t.Fatal(e)
	}
	for _, intel := range []Intelligence{first, second} {
		b, _ := json.Marshal(intel)
		if !bytes.Contains(b, []byte(raw)) || intel.Masked || !intel.Encrypted {
			t.Fatal("original response or encryption flag missing")
		}
	}
	var one, two []byte
	e = s.transaction(func(tx *sql.Tx) error {
		if e := tx.QueryRow("SELECT ciphertext FROM intelligence WHERE id=?", first.ID).Scan(&one); e != nil {
			return e
		}
		return tx.QueryRow("SELECT ciphertext FROM intelligence WHERE id=?", second.ID).Scan(&two)
	})
	if e != nil {
		t.Fatal(e)
	}
	if bytes.Equal(one, two) {
		t.Fatal("nonce reused")
	}
	nonce := one[:s.aead.NonceSize()]
	plain, e := s.aead.Open(nil, nonce, one[len(nonce):], []byte(first.ID+":"+p.ID+":"+task.ID))
	if e != nil || !bytes.HasPrefix(plain, []byte(intelEnvelope)) || !bytes.Contains(plain, []byte(raw)) {
		t.Fatal("secret not recoverable")
	}
	if _, e = s.aead.Open(nil, nonce, one[len(nonce):], []byte(first.ID+":"+other.ID+":"+task.ID)); e == nil {
		t.Fatal("AAD permits cross-project decrypt")
	}
	state, e := s.State()
	if e != nil {
		t.Fatal(e)
	}
	body, _ := json.Marshal(state)
	if !bytes.Contains(body, []byte(raw)) {
		t.Fatal("state did not return original intelligence")
	}
	root := s.Root
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	filepath.Walk(root, func(path string, info os.FileInfo, e error) error {
		if e != nil {
			t.Fatal(e)
		}
		if !info.IsDir() {
			b, e := os.ReadFile(path)
			if e != nil {
				t.Fatal(e)
			}
			if bytes.Contains(b, []byte(raw)) {
				t.Fatalf("plaintext on disk: %s", path)
			}
		}
		return nil
	})
}
func TestMissingOrWrongKeyRefusesExistingSecrets(t *testing.T) {
	for _, missing := range []bool{true, false} {
		t.Run(map[bool]string{true: "missing", false: "wrong"}[missing], func(t *testing.T) {
			s := testStore(t)
			p := testProject(t, s)
			if _, e := s.CreateIntel(p.ID, "", "token", "synthetic-token", "test"); e != nil {
				t.Fatal(e)
			}
			root := s.Root
			s.Close()
			key := filepath.Join(root, "secret.key")
			if missing {
				if e := os.Remove(key); e != nil {
					t.Fatal(e)
				}
			} else {
				if e := os.WriteFile(key, bytes.Repeat([]byte{1}, 32), 0600); e != nil {
					t.Fatal(e)
				}
			}
			opened, e := Open(root)
			if e == nil {
				opened.Close()
				t.Fatal("accepted missing/wrong secret key")
			}
		})
	}
}
func TestEmptyWorkspaceAndProcessLock(t *testing.T) {
	s := testStore(t)
	empty, e := s.State()
	if e != nil || len(empty.Projects) != 0 || len(empty.Tasks) != 0 {
		t.Fatal("auto-seeded")
	}
	if duplicate, e := Open(s.Root); e == nil {
		duplicate.Close()
		t.Fatal("two schedulers on same database")
	}
}
func TestConcurrentStateAndScheduler(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	if _, e := s.Action(task.ID, "start"); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 8; j++ {
				if _, e := s.State(); e != nil {
					t.Error(e)
				}
				if e := s.Advance(); e != nil {
					t.Error(e)
				}
			}
		}()
	}
	wg.Wait()
	final, e := s.Task(task.ID)
	if e != nil || len(final.Evidence) != 5 || len(final.Findings) != 1 {
		t.Fatal("race duplicate facts", e)
	}
}
