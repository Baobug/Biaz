package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"baiz/internal/agent/contract"
	"baiz/internal/execution"
	"baiz/internal/host"
)

type diagnosticBuffer struct {
	text      strings.Builder
	remaining int
}

func (b *diagnosticBuffer) Write(raw []byte) (int, error) {
	n := len(raw)
	if b.remaining > 0 {
		size := min(n, b.remaining)
		b.text.Write(raw[:size])
		b.remaining -= size
	}
	return n, nil
}

// Prefer the native search engine for large decompiled trees; the Go search
// path remains available on machines without rg. Arguments never pass a shell.
func (e *engine) nativeGrep(ctx context.Context, base, glob, pattern string, offset, limit int) (contract.ToolResult, bool, error) {
	path, err := exec.LookPath("rg")
	if err != nil {
		return contract.ToolResult{}, false, nil
	}
	rel, err := filepath.Rel(e.spec.Workspace, base)
	if err != nil {
		return contract.ToolResult{}, true, err
	}
	job, cancel := context.WithCancel(ctx)
	defer cancel()
	args := []string{"--json", "--hidden", "--no-ignore", "--sort", "path", "--glob", "!**/.git/**", "--glob", "!**/.baiz2-agent/**", "--glob", "!**/.baiz-agent/**"}
	if glob != "" {
		if strings.Contains(glob, "/") && rel != "." {
			glob = filepath.ToSlash(filepath.Join(rel, glob))
		}
		args = append(args, "--glob", glob)
	}
	args = append(args, "-e", pattern, "--", rel)
	cmd := exec.CommandContext(job, path, args...)
	cmd.Dir = e.spec.Workspace
	if len(e.spec.Env) > 0 {
		cmd.Env = e.spec.Env
	}
	diagnostic := &diagnosticBuffer{remaining: 4096}
	cmd.Stderr = diagnostic
	out, err := cmd.StdoutPipe()
	if err != nil {
		return contract.ToolResult{}, true, err
	}
	process, startErr := host.Start(cmd)
	if startErr != nil {
		err = startErr
		return contract.ToolResult{}, true, err
	}
	matches := []any{}
	seen := 0
	more := false
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 4096), 2<<20)
	for scan.Scan() {
		var event struct {
			Type string
			Data struct {
				Path  struct{ Text string }
				Lines struct{ Text string }
				Line  int `json:"line_number"`
			}
		}
		if err = json.Unmarshal(scan.Bytes(), &event); err != nil {
			cancel()
			break
		}
		if event.Type != "match" {
			continue
		}
		seen++
		if seen <= offset {
			continue
		}
		if len(matches) == limit {
			more = true
			cancel()
			break
		}
		file, pathErr := execution.Path(e.spec.Workspace, event.Data.Path.Text)
		if pathErr != nil {
			err = pathErr
			cancel()
			break
		}
		name, _ := filepath.Rel(e.spec.Workspace, file)
		text := strings.TrimSuffix(strings.TrimSuffix(event.Data.Lines.Text, "\n"), "\r")
		if len(text) > 8192 {
			text = strings.ToValidUTF8(text[:8192], "") + " [行预览截断；按行号读取原文]"
		}
		matches = append(matches, map[string]any{"path": filepath.ToSlash(name), "line": event.Data.Line, "text": text})
	}
	if scanErr := scan.Err(); scanErr != nil {
		err = scanErr
		cancel()
	}
	waitErr := process.Wait()
	if ctx.Err() != nil {
		return contract.ToolResult{}, true, ctx.Err()
	}
	if err != nil {
		return contract.ToolResult{}, true, err
	}
	var warning string
	if waitErr != nil && !more {
		if status, ok := waitErr.(*exec.ExitError); !ok || status.ExitCode() != 1 {
			warning = fmt.Sprintf("rg: %v; %s", waitErr, diagnostic.text.String())
		}
	}
	result, resultErr := jsonTool(map[string]any{"matches": matches, "has_more": more, "next_offset": offset + len(matches), "engine": "ripgrep", "warning": warning})
	result.Error = warning != ""
	return result, true, resultErr
}
