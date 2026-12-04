package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsStoreUnicodeAndLiteralURICharacters(t *testing.T) {
	root := filepath.Join(t.TempDir(), "资料 空格 & 百分比%#")
	s, e := Open(root)
	if e != nil {
		t.Fatal(e)
	}
	project, e := s.CreateProject("Windows fixture", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	s.Close()
	if _, e = os.Stat(filepath.Join(root, "baiz.sqlite")); e != nil {
		t.Fatal("database created at wrong path", e)
	}
	s, e = Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	state, e := s.StateFor(project.ID, "")
	if e != nil || len(state.Projects) != 1 {
		t.Fatal(e)
	}
}
