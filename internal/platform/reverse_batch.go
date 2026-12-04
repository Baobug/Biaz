package platform

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed reverse_helpers/BaizJadxBatch.java
var jadxBatchSource []byte

func normalizeReverseRequest(r reverseToolRequest) (reverseToolRequest, error) {
	if r.Mode != "" && r.Mode != "auto" && r.Mode != "full" {
		return r, bad("mode 只能是 auto/full")
	}
	if r.Tool != "jadx" && (r.Mode != "" || len(r.Classes) > 0) {
		return r, bad("只有 JADX 支持 mode/classes")
	}
	if r.Tool == "jadx" {
		if r.Class != "" && len(r.Classes) > 0 {
			return r, bad("class 与 classes 不能同时使用")
		}
		if len(r.Classes) > 32 {
			return r, bad("每批最多32个类")
		}
		for _, c := range r.Classes {
			if len(c) > 400 || !decompileClass.MatchString(c) {
				return r, bad("JADX 类名无效")
			}
		}
		r.Classes = slices.Clone(r.Classes)
		slices.Sort(r.Classes)
		r.Classes = slices.Compact(r.Classes)
		if len(r.Classes) == 1 {
			r.Class = r.Classes[0]
			r.Classes = nil
		}
		if r.Mode == "full" && (r.Class != "" || len(r.Classes) > 0) {
			return r, bad("全量模式不接受类选择器")
		}
		if r.Class == "" && len(r.Classes) == 0 && r.Mode != "full" {
			r.Tool = "dex_index"
			r.Mode = ""
		}
	}
	return r, nil
}

// Support the official ZIP layout and Homebrew's libexec layout. Never guess
// an arbitrary user command or silently turn a requested batch into a full pass.
func jadxLibraries(binary string) []string {
	p, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return nil
	}
	for _, dir := range []string{filepath.Join(filepath.Dir(p), "..", "lib"), filepath.Join(filepath.Dir(p), "..", "libexec", "lib")} {
		jars, _ := filepath.Glob(filepath.Join(dir, "*.jar"))
		found := false
		for _, jar := range jars {
			if strings.HasPrefix(filepath.Base(jar), "jadx-") {
				found = true
			}
		}
		if found {
			slices.Sort(jars)
			return jars
		}
	}
	return nil
}

func reverseToolIdentity(binary string, tc Toolchain) string {
	identity := binary
	paths := append([]string{binary, filepath.Join(tc.JavaHome, "bin", "java")}, jadxLibraries(binary)...)
	for _, p := range paths {
		if i, e := os.Stat(p); e == nil {
			identity += fmt.Sprintf("\x00%s:%d:%d", p, i.Size(), i.ModTime().UnixNano())
		}
	}
	return identity
}

func (rt *RuntimeIntegration) batchCommand(tc Toolchain, binary, source, output string, classes []string) (string, []string, error) {
	jars := jadxLibraries(binary)
	if len(jars) == 0 {
		return "", nil, bad("当前 JADX 安装没有可用 API JAR；请使用 class 单类请求，不能批量退化成全量反编译")
	}
	h := sha256.Sum256(jadxBatchSource)
	dir, err := workspaceDir(rt.store.Root, filepath.Join("tools", "jadx-batch", hex.EncodeToString(h[:8])))
	if err != nil {
		return "", nil, err
	}
	// Host-owned helper is embedded in Baiz, outside the agent workspace.
	path := filepath.Join(dir, "BaizJadxBatch.java")
	if err = workspaceWrite(dir, "BaizJadxBatch.java", jadxBatchSource); err != nil {
		return "", nil, err
	}
	args := []string{"-Xms128m", "-Xmx4g", "--class-path", strings.Join(jars, string(os.PathListSeparator)), path, source, output}
	return filepath.Join(tc.JavaHome, "bin", "java"), append(args, classes...), nil
}
