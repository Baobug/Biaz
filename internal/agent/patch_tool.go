package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"baiz/internal/agent/contract"
	"baiz/internal/agent/tool"
	"baiz/internal/execution"
)

type filePatch struct {
	path, action  string
	lines         []string
	before, after []byte
	exists        bool
}

func parseFilePatches(patch string) ([]filePatch, error) {
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(patch, "\r\n", "\n"), "\n"), "\n")
	if len(lines) < 3 || lines[0] != "*** Begin Patch" || lines[len(lines)-1] != "*** End Patch" {
		return nil, fmt.Errorf("patch must start with *** Begin Patch and end with *** End Patch")
	}
	files := []filePatch{}
	seen := map[string]bool{}
	for _, line := range lines[1 : len(lines)-1] {
		action, path := "", ""
		for _, kind := range []string{"Add", "Update", "Delete"} {
			prefix := "*** " + kind + " File: "
			if strings.HasPrefix(line, prefix) {
				action, path = kind, strings.TrimPrefix(line, prefix)
				break
			}
		}
		if action != "" {
			if strings.TrimSpace(path) == "" || seen[path] {
				return nil, fmt.Errorf("patch has an empty or duplicate path")
			}
			seen[path] = true
			files = append(files, filePatch{path: path, action: action})
			continue
		}
		if len(files) == 0 {
			return nil, fmt.Errorf("patch content appears before a file header")
		}
		files[len(files)-1].lines = append(files[len(files)-1].lines, line)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("patch has no file changes")
	}
	return files, nil
}

func derivePatch(content string, lines []string) (string, error) {
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "@@") {
		return "", fmt.Errorf("update requires @@ context hunks")
	}
	current := strings.Split(content, "\n")
	position := 0
	for i := 0; i < len(lines); {
		if !strings.HasPrefix(lines[i], "@@") {
			return "", fmt.Errorf("expected @@ hunk header")
		}
		i++
		old, updated := []string{}, []string{}
		end := false
		for i < len(lines) && !strings.HasPrefix(lines[i], "@@") {
			line := lines[i]
			i++
			if line == "*** End of File" {
				end = true
				continue
			}
			if line == "\\ No newline at end of file" {
				continue
			}
			if line == "" {
				return "", fmt.Errorf("hunk lines need a space, + or - prefix")
			}
			switch line[0] {
			case ' ':
				old = append(old, line[1:])
				updated = append(updated, line[1:])
			case '-':
				old = append(old, line[1:])
			case '+':
				updated = append(updated, line[1:])
			default:
				return "", fmt.Errorf("invalid patch line: %s", line)
			}
		}
		if len(old) == 0 {
			return "", fmt.Errorf("update needs original context; use Add File for new files")
		}
		at := -1
		for candidate := position; candidate+len(old) <= len(current); candidate++ {
			same := true
			for j := range old {
				if old[j] != current[candidate+j] {
					same = false
					break
				}
			}
			following := candidate + len(old)
			if same && (!end || following == len(current) || following == len(current)-1 && current[following] == "") {
				if at >= 0 {
					return "", fmt.Errorf("ambiguous patch context; include more exact lines")
				}
				at = candidate
			}
		}
		if at < 0 {
			return "", fmt.Errorf("patch context does not match current file")
		}
		next := append([]string{}, current[:at]...)
		next = append(next, updated...)
		next = append(next, current[at+len(old):]...)
		current = next
		position = at + len(updated)
	}
	return strings.Join(current, "\n"), nil
}

func (e *engine) registerPatchTool(add toolAdder) {
	add("apply_patch", "应用结构化补丁：*** Begin Patch / *** Add File: path / *** Update File: path（@@ 与空格、-、+行）/ *** Delete File: path / *** End Patch。先验证全部文件；上下文不唯一或文件已变更则报错，不猜测。", tool.Object(map[string]any{"patch": tool.String()}, "patch"), false, false, func(ctx context.Context, c contract.Call) (contract.ToolResult, error) {
		var a struct{ Patch string }
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return contract.ToolResult{}, err
		}
		files, err := parseFilePatches(a.Patch)
		if err != nil {
			return contract.ToolResult{}, err
		}
		paths := map[string]bool{}
		for i := range files {
			f := &files[i]
			path, err := execution.Path(e.spec.Workspace, f.path)
			if err != nil {
				return contract.ToolResult{}, err
			}
			if paths[path] {
				return contract.ToolResult{}, fmt.Errorf("duplicate normalized patch path")
			}
			paths[path] = true
			info, statErr := os.Stat(path)
			f.exists = statErr == nil
			if statErr != nil && !os.IsNotExist(statErr) {
				return contract.ToolResult{}, statErr
			}
			if info != nil && !info.Mode().IsRegular() {
				return contract.ToolResult{}, fmt.Errorf("patch target must be a regular file")
			}
			if f.action == "Add" {
				if f.exists {
					return contract.ToolResult{}, fmt.Errorf("Add File target already exists: %s", f.path)
				}
				text := []string{}
				for _, line := range f.lines {
					if !strings.HasPrefix(line, "+") {
						return contract.ToolResult{}, fmt.Errorf("Add File lines need + prefix")
					}
					text = append(text, line[1:])
				}
				f.after = []byte(strings.Join(text, "\n"))
				if len(text) > 0 {
					f.after = append(f.after, '\n')
				}
				continue
			}
			f.before, err = readEditableFile(path)
			if err != nil {
				return contract.ToolResult{}, err
			}
			if f.action == "Delete" {
				if len(f.lines) != 0 {
					return contract.ToolResult{}, fmt.Errorf("Delete File does not take content")
				}
				continue
			}
			content := string(f.before)
			crlf := strings.Contains(content, "\r\n") && !strings.Contains(strings.ReplaceAll(content, "\r\n", ""), "\n")
			if crlf {
				content = strings.ReplaceAll(content, "\r\n", "\n")
			}
			updated, err := derivePatch(content, f.lines)
			if err != nil {
				return contract.ToolResult{}, fmt.Errorf("%s: %w", f.path, err)
			}
			if crlf {
				updated = strings.ReplaceAll(updated, "\n", "\r\n")
			}
			f.after = []byte(updated)
		}
		for _, f := range files {
			path, _ := execution.Path(e.spec.Workspace, f.path)
			revision := "missing"
			if f.exists {
				revision = fileDigest(f.before)
			}
			if err = checkRevision(path, revision); err != nil {
				return contract.ToolResult{}, err
			}
		}
		// The team write lane serializes native mutations. Roll back applied
		// files on cancellation or I/O failure rather than reporting partial success.
		applied := 0
		for i, f := range files {
			path, pathErr := execution.Path(e.spec.Workspace, f.path)
			err = pathErr
			if err == nil {
				expected := "missing"
				if f.exists {
					expected = fileDigest(f.before)
				}
				err = checkRevision(path, expected)
			}
			if err == nil {
				err = ctx.Err()
			}
			if err == nil {
				if f.action == "Delete" {
					path, pathErr := execution.Path(e.spec.Workspace, f.path)
					err = pathErr
					if err == nil {
						err = os.Remove(path)
					}
				} else {
					err = execution.Write(e.spec.Workspace, f.path, f.after)
				}
			}
			if err != nil {
				rollback := []string{}
				for j := applied - 1; j >= 0; j-- {
					old := files[j]
					var restoreErr error
					target, pathErr := execution.Path(e.spec.Workspace, old.path)
					restoreErr = pathErr
					if restoreErr == nil {
						expected := "missing"
						if old.action != "Delete" {
							expected = fileDigest(old.after)
						}
						restoreErr = checkRevision(target, expected)
					}
					if restoreErr != nil {
						rollback = append(rollback, "preserved changed file "+old.path+": "+restoreErr.Error())
						continue
					}
					if old.exists {
						restoreErr = execution.Write(e.spec.Workspace, old.path, old.before)
					} else {
						path, pathErr := execution.Path(e.spec.Workspace, old.path)
						restoreErr = pathErr
						if restoreErr == nil {
							restoreErr = os.Remove(path)
						}
					}
					if restoreErr != nil {
						rollback = append(rollback, restoreErr.Error())
					}
				}
				return contract.ToolResult{}, fmt.Errorf("patch stopped at %s: %w; rollback errors: %s", f.path, err, strings.Join(rollback, "; "))
			}
			applied = i + 1
		}
		changes := []any{}
		for _, f := range files {
			changes = append(changes, map[string]any{"path": f.path, "action": f.action, "sha256": fileDigest(f.after)})
		}
		return jsonTool(map[string]any{"applied": changes})
	})
}
