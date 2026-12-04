package platform

import (
	"runtime"
	"strings"
	"testing"
)

func TestHostShellContextIsSharedWithChildren(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := runtimeTask(t, s, p)
	task.Runtime.Subagents = []RuntimeItem{{ID: "fixture-child", Name: "fixture child", Enabled: true, Role: "specialist", Content: "Synthetic role"}}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	spec, _, e := rt.prepare(task, "backend", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(spec.System, runtime.GOOS+"/"+runtime.GOARCH) {
		t.Fatal("root missing host context")
	}
	if len(spec.Roles) == 0 {
		t.Fatal("child role not prepared")
	}
	for _, role := range spec.Roles {
		if !strings.Contains(role.Instructions, runtime.GOOS+"/"+runtime.GOARCH) || !strings.Contains(role.Instructions, "PowerShell") {
			t.Fatal("child missing host shell", role.ID)
		}
	}
}
