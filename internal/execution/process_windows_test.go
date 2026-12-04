package execution

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWindowsShellUTF8ExitAndCancellation(t *testing.T) {
	root := t.TempDir()
	out, code, e := Shell(context.Background(), root, `Write-Output '中文 fixture'; exit 7`, os.Environ(), "unicode")
	if code != 7 || e == nil || !strings.Contains(out, "中文 fixture") {
		t.Fatal(out, code, e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, _, e = Shell(ctx, root, `Start-Sleep -Seconds 30`, os.Environ(), "cancel")
	if e == nil || time.Since(started) > 5*time.Second {
		t.Fatal("PowerShell process not cancelled", e)
	}
}
