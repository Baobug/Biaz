package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"baiz/internal/agent/contract"
	"baiz/internal/agent/tool"
	"baiz/internal/execution"
)

type toolAdder func(string, string, map[string]any, bool, bool, func(context.Context, contract.Call) (contract.ToolResult, error))

func jsonTool(value any) (contract.ToolResult, error) {
	raw, err := json.Marshal(value)
	return contract.ToolResult{Text: string(raw)}, err
}

func fileSchema(properties map[string]any, required ...string) map[string]any {
	properties["path"], properties["file_path"] = tool.String(), tool.String()
	schema := tool.Object(properties, required...)
	schema["anyOf"] = []any{map[string]any{"required": []string{"path"}}, map[string]any{"required": []string{"file_path"}}}
	return schema
}

func fileArgument(path, alternate string) (string, error) {
	if path == "" {
		path = alternate
	}
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("path is required")
	}
	if alternate != "" && alternate != path {
		return "", fmt.Errorf("path and file_path disagree")
	}
	return path, nil
}

func fileDigest(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

func checkRevision(path, expected string) error {
	if expected == "" {
		return nil
	}
	info, statErr := os.Lstat(path)
	if expected == "missing" && os.IsNotExist(statErr) {
		return nil
	}
	if statErr != nil {
		return statErr
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("revision target must be a regular file")
	}
	f, err := os.Open(path)
	if expected == "missing" && os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return err
	}
	if !strings.EqualFold(expected, hex.EncodeToString(h.Sum(nil))) {
		return fmt.Errorf("file changed: expected_sha256 does not match; read current content before editing")
	}
	return nil
}

func (e *engine) registerFileTools(add toolAdder) {
	read := func(ctx context.Context, call contract.Call) (contract.ToolResult, error) {
		var a struct {
			Path          string
			FilePath      string `json:"file_path"`
			Offset, Limit int
			ByteOffset    int64 `json:"byte_offset"`
			MaxBytes      int   `json:"max_bytes"`
		}
		if err := json.Unmarshal(call.Arguments, &a); err != nil {
			return contract.ToolResult{}, err
		}
		name, err := fileArgument(a.Path, a.FilePath)
		if err != nil {
			return contract.ToolResult{}, err
		}
		path, err := execution.Path(e.spec.Workspace, name)
		if err != nil {
			return contract.ToolResult{}, err
		}
		f, err := os.Open(path)
		if err != nil {
			return contract.ToolResult{}, err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return contract.ToolResult{}, err
		}
		if !info.Mode().IsRegular() {
			return contract.ToolResult{}, fmt.Errorf("read requires a regular file; use list_directory for directories")
		}
		if a.ByteOffset > info.Size() {
			return contract.ToolResult{}, fmt.Errorf("byte_offset exceeds file size")
		}
		if a.Offset == 0 {
			a.Offset = 1
		}
		if a.Limit == 0 {
			a.Limit = 2000
		}
		if a.MaxBytes == 0 {
			a.MaxBytes = 24 << 10
		}
		if a.ByteOffset > 0 && a.Offset > 1 {
			return contract.ToolResult{}, fmt.Errorf("use offset or byte_offset, not both")
		}
		if _, err = f.Seek(a.ByteOffset, io.SeekStart); err != nil {
			return contract.ToolResult{}, err
		}
		reader := bufio.NewReader(f)
		position := a.ByteOffset
		for line := 1; line < a.Offset; {
			if err := ctx.Err(); err != nil {
				return contract.ToolResult{}, err
			}
			part, readErr := reader.ReadSlice('\n')
			position += int64(len(part))
			if readErr == nil {
				line++
			} else if readErr == io.EOF {
				break
			} else if readErr != bufio.ErrBufferFull {
				return contract.ToolResult{}, readErr
			}
		}
		raw, err := io.ReadAll(io.LimitReader(reader, int64(a.MaxBytes)+1))
		if err != nil {
			return contract.ToolResult{}, err
		}
		cut := min(len(raw), a.MaxBytes)
		lines := 0
		for at, c := range raw[:cut] {
			if c == '\n' {
				lines++
				if lines == a.Limit {
					cut = at + 1
					break
				}
			}
		}
		if cut < len(raw) && lines < a.Limit {
			if at := bytes.LastIndexByte(raw[:cut], '\n'); at >= 0 {
				cut = at + 1
			}
		}
		for trim := 0; trim < utf8.UTFMax && cut > 0 && !utf8.Valid(raw[:cut]); trim++ {
			cut--
		}
		if !utf8.Valid(raw[:cut]) || cut == 0 && len(raw) > 0 {
			return contract.ToolResult{}, fmt.Errorf("file is not readable UTF-8 text; use read_image or a binary/encoding tool")
		}
		if bytes.IndexByte(raw[:cut], 0) >= 0 {
			return contract.ToolResult{}, fmt.Errorf("binary file; use read_image or a binary inspection tool")
		}
		text := string(raw[:cut])
		next := position + int64(cut)
		if next < info.Size() {
			text += fmt.Sprintf("\n[分页预览；完整原文仍在 %s；next_byte_offset=%d；本次起点=%d；文件总字节=%d]", name, next, position, info.Size())
		}
		return contract.ToolResult{Text: text}, ctx.Err()
	}
	readSchema := fileSchema(map[string]any{"offset": map[string]any{"type": "integer", "minimum": 1}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 10000}, "byte_offset": map[string]any{"type": "integer", "minimum": 0}, "max_bytes": map[string]any{"type": "integer", "minimum": 256, "maximum": 262144}})
	for _, name := range []string{"workspace_read", "read", "read_file"} {
		add(name, "读取工作区 UTF-8 原文；offset 为起始行（从1计），limit 为行数；长文件按 next_byte_offset 续读，不丢弃敏感字段。", readSchema, true, false, read)
	}
	write := func(ctx context.Context, call contract.Call) (contract.ToolResult, error) {
		var a struct {
			Path, Content string
			FilePath      string `json:"file_path"`
			Expected      string `json:"expected_sha256"`
		}
		if err := json.Unmarshal(call.Arguments, &a); err != nil {
			return contract.ToolResult{}, err
		}
		name, err := fileArgument(a.Path, a.FilePath)
		if err != nil {
			return contract.ToolResult{}, err
		}
		path, err := execution.Path(e.spec.Workspace, name)
		if err != nil {
			return contract.ToolResult{}, err
		}
		if err = checkRevision(path, a.Expected); err != nil {
			return contract.ToolResult{}, err
		}
		if err = ctx.Err(); err == nil {
			err = execution.Write(e.spec.Workspace, name, []byte(a.Content))
		}
		if err != nil {
			return contract.ToolResult{}, err
		}
		return jsonTool(map[string]any{"path": name, "bytes": len(a.Content), "sha256": fileDigest([]byte(a.Content))})
	}
	for _, name := range []string{"workspace_write", "write", "write_file"} {
		add(name, "原子写入工作区文件。expected_sha256 可防止覆盖并发更新，missing 表示仅新建。", fileSchema(map[string]any{"content": tool.String(), "expected_sha256": tool.String()}, "content"), false, false, write)
	}
	add("edit", "精确替换文件内容；先读原文。默认要求 old_string 唯一，replace_all 才替换全部；保留 CRLF，支持 expected_sha256 防并发覆盖。", fileSchema(map[string]any{"old_string": map[string]any{"type": "string", "minLength": 1}, "new_string": tool.String(), "replace_all": map[string]any{"type": "boolean"}, "expected_sha256": tool.String()}, "old_string", "new_string"), false, false, func(ctx context.Context, call contract.Call) (contract.ToolResult, error) {
		var a struct {
			Path     string
			FilePath string `json:"file_path"`
			Old      string `json:"old_string"`
			New      string `json:"new_string"`
			All      bool   `json:"replace_all"`
			Expected string `json:"expected_sha256"`
		}
		if err := json.Unmarshal(call.Arguments, &a); err != nil {
			return contract.ToolResult{}, err
		}
		name, err := fileArgument(a.Path, a.FilePath)
		if err != nil {
			return contract.ToolResult{}, err
		}
		path, err := execution.Path(e.spec.Workspace, name)
		if err != nil {
			return contract.ToolResult{}, err
		}
		raw, err := readEditableFile(path)
		if err != nil {
			return contract.ToolResult{}, err
		}
		if a.Expected != "" && !strings.EqualFold(a.Expected, fileDigest(raw)) {
			return contract.ToolResult{}, fmt.Errorf("file changed: read current content before editing")
		}
		content := string(raw)
		crlf := strings.Contains(content, "\r\n") && !strings.Contains(strings.ReplaceAll(content, "\r\n", ""), "\n")
		if crlf {
			content = strings.ReplaceAll(content, "\r\n", "\n")
			a.Old = strings.ReplaceAll(a.Old, "\r\n", "\n")
			a.New = strings.ReplaceAll(a.New, "\r\n", "\n")
		}
		count := strings.Count(content, a.Old)
		if a.Old == "" || a.Old == a.New || count == 0 || count > 1 && !a.All {
			return contract.ToolResult{}, fmt.Errorf("edit rejected: old_string must match uniquely (found %d); use exact context or explicit replace_all", count)
		}
		n := 1
		if a.All {
			n = -1
		}
		updated := strings.Replace(content, a.Old, a.New, n)
		if crlf {
			updated = strings.ReplaceAll(updated, "\n", "\r\n")
		}
		if err = ctx.Err(); err == nil {
			err = checkRevision(path, fileDigest(raw))
		}
		if err == nil {
			err = execution.Write(e.spec.Workspace, name, []byte(updated))
		}
		if err != nil {
			return contract.ToolResult{}, err
		}
		return jsonTool(map[string]any{"path": name, "replacements": func() int {
			if a.All {
				return count
			}
			return 1
		}(), "sha256": fileDigest([]byte(updated))})
	})
	e.registerPatchTool(add)
	e.registerFileSearch(add)
	add("read_image", "读取工作区 PNG/JPEG/GIF/WebP 图像并以图像内容交给模型，最多8MiB。", fileSchema(map[string]any{}), true, false, func(ctx context.Context, call contract.Call) (contract.ToolResult, error) {
		var a struct {
			Path     string
			FilePath string `json:"file_path"`
		}
		json.Unmarshal(call.Arguments, &a)
		name, err := fileArgument(a.Path, a.FilePath)
		if err != nil {
			return contract.ToolResult{}, err
		}
		path, err := execution.Path(e.spec.Workspace, name)
		if err != nil {
			return contract.ToolResult{}, err
		}
		f, err := os.Open(path)
		if err != nil {
			return contract.ToolResult{}, err
		}
		defer f.Close()
		raw, err := io.ReadAll(io.LimitReader(f, (8<<20)+1))
		if err != nil {
			return contract.ToolResult{}, err
		}
		mime := http.DetectContentType(raw)
		if len(raw) > 8<<20 || !strings.HasPrefix(mime, "image/") {
			return contract.ToolResult{}, fmt.Errorf("read_image requires an image of at most 8MiB")
		}
		return contract.ToolResult{Text: "图像原文：" + name, Content: []any{map[string]any{"type": "input_image", "image_url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)}}}, ctx.Err()
	})
}

func readEditableFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 32<<20 {
		return nil, fmt.Errorf("edit requires a regular text file of at most 32MiB; use streaming shell tools for larger files")
	}
	raw, err := io.ReadAll(io.LimitReader(f, (32<<20)+1))
	if len(raw) > 32<<20 {
		return nil, fmt.Errorf("file grew beyond edit budget")
	}
	if err == nil && (!utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0) {
		err = fmt.Errorf("edit requires UTF-8 text; original encoding was not changed")
	}
	return raw, err
}

func globMatch(pattern, name string) bool {
	p, n := strings.Split(filepath.ToSlash(pattern), "/"), strings.Split(filepath.ToSlash(name), "/")
	var match func(int, int) bool
	match = func(i, j int) bool {
		if i == len(p) {
			return j == len(n)
		}
		if p[i] == "**" {
			return match(i+1, j) || j < len(n) && match(i, j+1)
		}
		if j == len(n) {
			return false
		}
		ok, _ := filepath.Match(p[i], n[j])
		return ok && match(i+1, j+1)
	}
	return match(0, 0)
}

func walkTaskFiles(ctx context.Context, root, base string, visit func(string, string, fs.DirEntry) error) error {
	return filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if path != base && (entry.Name() == ".git" || (entry.Name() == ".baiz2-agent" || entry.Name() == ".baiz-agent")) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		return visit(filepath.ToSlash(rel), path, entry)
	})
}

func (e *engine) registerFileSearch(add toolAdder) {
	add("list_directory", "列出工作区目录的直接子项；返回类型、大小和名称，不省略凭证文件。", tool.Object(map[string]any{"path": tool.String()}), true, false, func(ctx context.Context, c contract.Call) (contract.ToolResult, error) {
		var a struct{ Path string }
		json.Unmarshal(c.Arguments, &a)
		if a.Path == "" {
			a.Path = "."
		}
		path, err := execution.Path(e.spec.Workspace, a.Path)
		if err != nil {
			return contract.ToolResult{}, err
		}
		items, err := os.ReadDir(path)
		if err != nil {
			return contract.ToolResult{}, err
		}
		out := []any{}
		for _, item := range items {
			if item.Name() == ".git" || (item.Name() == ".baiz2-agent" || item.Name() == ".baiz-agent") {
				continue
			}
			info, err := item.Info()
			if err != nil {
				return contract.ToolResult{}, err
			}
			out = append(out, map[string]any{"name": item.Name(), "directory": item.IsDir(), "symlink": info.Mode()&os.ModeSymlink != 0, "bytes": info.Size()})
		}
		return jsonTool(out)
	})
	props := map[string]any{"pattern": tool.String(), "path": tool.String(), "offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000}}
	add("glob", "按相对路径模式查找文件，支持 **/*.java；offset/limit 分页，返回 has_more。", tool.Object(props, "pattern"), true, false, func(ctx context.Context, c contract.Call) (contract.ToolResult, error) {
		var a struct {
			Pattern, Path string
			Offset, Limit int
		}
		json.Unmarshal(c.Arguments, &a)
		if a.Path == "" {
			a.Path = "."
		}
		if a.Limit == 0 {
			a.Limit = 200
		}
		base, err := execution.Path(e.spec.Workspace, a.Path)
		if err != nil {
			return contract.ToolResult{}, err
		}
		out := []string{}
		seen := 0
		more := false
		err = walkTaskFiles(ctx, e.spec.Workspace, base, func(rel, path string, item fs.DirEntry) error {
			if item.IsDir() || !globMatch(a.Pattern, func() string { v, _ := filepath.Rel(base, path); return filepath.ToSlash(v) }()) {
				return nil
			}
			seen++
			if seen <= a.Offset {
				return nil
			}
			if len(out) == a.Limit {
				more = true
				return fs.SkipAll
			}
			out = append(out, rel)
			return nil
		})
		if err != nil {
			return contract.ToolResult{}, err
		}
		return jsonTool(map[string]any{"files": out, "has_more": more, "next_offset": a.Offset + len(out)})
	})
	add("grep", "检索工作区 UTF-8 代码，返回文件、行号和原文；正则使用 Go RE2，支持 literal/case_insensitive、glob 和分页。", tool.Object(map[string]any{"pattern": tool.String(), "path": tool.String(), "glob": tool.String(), "literal": map[string]any{"type": "boolean"}, "case_insensitive": map[string]any{"type": "boolean"}, "offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000}}, "pattern"), true, false, func(ctx context.Context, c contract.Call) (contract.ToolResult, error) {
		var a struct {
			Pattern, Path, Glob string
			Literal             bool
			Ignore              bool `json:"case_insensitive"`
			Offset, Limit       int
		}
		json.Unmarshal(c.Arguments, &a)
		if a.Path == "" {
			a.Path = "."
		}
		if a.Limit == 0 {
			a.Limit = 200
		}
		pattern := a.Pattern
		if a.Literal {
			pattern = regexp.QuoteMeta(pattern)
		}
		if a.Ignore {
			pattern = "(?i)" + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return contract.ToolResult{}, err
		}
		base, err := execution.Path(e.spec.Workspace, a.Path)
		if err != nil {
			return contract.ToolResult{}, err
		}
		if result, available, nativeErr := e.nativeGrep(ctx, base, a.Glob, pattern, a.Offset, a.Limit); available {
			return result, nativeErr
		}
		out := []any{}
		seen := 0
		more := false
		err = walkTaskFiles(ctx, e.spec.Workspace, base, func(rel, path string, item fs.DirEntry) error {
			if item.IsDir() || a.Glob != "" && !globMatch(a.Glob, func() string {
				v, _ := filepath.Rel(base, path)
				if !strings.Contains(a.Glob, "/") {
					v = filepath.Base(v)
				}
				return filepath.ToSlash(v)
			}()) {
				return nil
			}
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			reader := bufio.NewReader(f)
			prefix, _ := reader.Peek(512)
			if bytes.IndexByte(prefix, 0) >= 0 {
				return nil
			}
			scan := bufio.NewScanner(reader)
			scan.Buffer(make([]byte, 4096), 4<<20)
			line := 0
			for scan.Scan() {
				if err := ctx.Err(); err != nil {
					return err
				}
				line++
				text := scan.Text()
				if !re.MatchString(text) {
					continue
				}
				seen++
				if seen <= a.Offset {
					continue
				}
				if len(out) == a.Limit {
					more = true
					return fs.SkipAll
				}
				preview := text
				if len(preview) > 8192 {
					preview = strings.ToValidUTF8(preview[:8192], "") + " [行预览截断；按行号读取原文]"
				}
				out = append(out, map[string]any{"path": rel, "line": line, "text": preview})
			}
			return scan.Err()
		})
		if err != nil {
			return contract.ToolResult{}, err
		}
		return jsonTool(map[string]any{"matches": out, "has_more": more, "next_offset": a.Offset + len(out)})
	})
}
