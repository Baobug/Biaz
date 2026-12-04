package device

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type UINode struct {
	Path          string `json:"path"`
	Fingerprint   string `json:"fingerprint"`
	Package       string `json:"package"`
	Class         string `json:"class"`
	ResourceID    string `json:"resource_id"`
	Text          string `json:"text"`
	Description   string `json:"description"`
	Bounds        [4]int `json:"bounds"`
	CenterX       int    `json:"center_x"`
	CenterY       int    `json:"center_y"`
	Clickable     bool   `json:"clickable"`
	Editable      bool   `json:"editable"`
	Scrollable    bool   `json:"scrollable"`
	Enabled       bool   `json:"enabled"`
	Focused       bool   `json:"focused"`
	Password      bool   `json:"password"`
	Checkable     bool   `json:"checkable"`
	Checked       bool   `json:"checked"`
	Selected      bool   `json:"selected"`
	LongClickable bool   `json:"long_clickable"`
}
type UIResult struct {
	OK               bool     `json:"ok"`
	Error            string   `json:"error,omitempty"`
	ActionDelivered  bool     `json:"action_delivered"`
	Package          string   `json:"package"`
	TargetPackage    string   `json:"target_package"`
	PermissionDialog bool     `json:"permission_dialog"`
	Bounds           [4]int   `json:"bounds"`
	DisplayWidth     int      `json:"display_width"`
	DisplayHeight    int      `json:"display_height"`
	Fingerprint      string   `json:"fingerprint"`
	Nodes            []UINode `json:"nodes"`
	Truncated        bool     `json:"truncated"`
	Screenshot       string   `json:"screenshot,omitempty"`
	ScreenshotError  string   `json:"screenshot_error,omitempty"`
	ImageWidth       int      `json:"image_width,omitempty"`
	ImageHeight      int      `json:"image_height,omitempty"`
	ImageScaled      bool     `json:"image_scaled,omitempty"`
}
type UIRequest struct {
	Package             string `json:"package"`
	Nonce               string `json:"nonce"`
	Action              string `json:"action"`
	URL                 string `json:"url,omitempty"`
	NodePath            string `json:"node_path,omitempty"`
	NodeFingerprint     string `json:"node_fingerprint,omitempty"`
	SnapshotFingerprint string `json:"snapshot_fingerprint,omitempty"`
	Text                string `json:"text,omitempty"`
	Append              bool   `json:"append,omitempty"`
	Direction           string `json:"direction,omitempty"`
	X                   *int   `json:"x,omitempty"`
	Y                   *int   `json:"y,omitempty"`
	ToX                 *int   `json:"to_x,omitempty"`
	ToY                 *int   `json:"to_y,omitempty"`
	DurationMS          int    `json:"duration_ms,omitempty"`
	Screenshot          bool   `json:"screenshot"`
	IncludeImage        bool   `json:"include_image"`
}

var uiPackage = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$`)

// UI streams artifacts from a one-shot shell process loaded from the unified
// APK. It creates no remote files and never force-stops the VPN application.
func (l *Lab) UI(ctx context.Context, request UIRequest, directory string) (UIResult, error) {
	var result UIResult
	if !uiPackage.MatchString(request.Package) {
		return result, fmt.Errorf("界面目标包名无效")
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return result, err
	}
	request.Nonce = hex.EncodeToString(nonce)
	raw, err := json.Marshal(request)
	if err != nil || len(raw) > 16384 {
		return result, fmt.Errorf("界面操作参数过长")
	}
	remote, err := l.CompanionPath(ctx)
	if err != nil {
		return result, err
	}
	process := "baiz-ui-" + request.Nonce
	defer l.stopUIProcess(process)
	callCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	args := []string{"-s", l.Serial, "shell", "CLASSPATH=" + remote, "app_process", "/system/bin", "--nice-name=" + process, "com.baiz.capture.UiRunner", base64.RawURLEncoding.EncodeToString(raw)}
	var out []byte
	if runner, ok := l.manager.options.Runner.(interface {
		RunOutput(context.Context, string, int, ...string) ([]byte, error)
	}); ok {
		out, err = runner.RunOutput(callCtx, l.binary, 16<<20, args...)
	} else {
		out, err = l.manager.options.Runner.Run(callCtx, l.binary, args...)
	}
	if err != nil {
		return result, fmt.Errorf("界面工具未返回确认，操作结果可能未知；请重新观察，不自动重放动作")
	}
	var payload struct {
		Nonce  string          `json:"nonce"`
		Result json.RawMessage `json:"result"`
		PNG    []byte          `json:"png"`
		JPEG   []byte          `json:"jpeg"`
	}
	found := false
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, "baiz_payload=") {
			continue
		}
		if found {
			return result, fmt.Errorf("界面工具返回重复确认")
		}
		found = true
		err = json.Unmarshal([]byte(strings.TrimPrefix(line, "baiz_payload=")), &payload)
	}
	if !found || err != nil || payload.Nonce != request.Nonce || len(payload.Result) > 1<<20 || len(payload.PNG) > 8<<20 || len(payload.JPEG) > 2<<20 {
		return result, fmt.Errorf("界面工具响应格式无效，操作结果可能未知；请重新观察")
	}
	if err = json.Unmarshal(payload.Result, &result); err != nil || len(result.Nodes) > 512 {
		return UIResult{}, fmt.Errorf("界面工具响应格式无效")
	}
	if result.OK && result.TargetPackage != request.Package {
		return UIResult{}, fmt.Errorf("界面观察目标与任务不符")
	}
	if result.Screenshot != "" && (result.Screenshot != "screen.png" || len(payload.PNG) == 0 || request.IncludeImage && len(payload.JPEG) == 0) {
		return UIResult{}, fmt.Errorf("界面截图响应无效")
	}
	if err = os.WriteFile(filepath.Join(directory, "result.json"), payload.Result, 0600); err != nil {
		return result, err
	}
	if result.Screenshot != "" {
		if err = os.WriteFile(filepath.Join(directory, "screen.png"), payload.PNG, 0600); err != nil {
			return result, err
		}
		if request.IncludeImage {
			if err = os.WriteFile(filepath.Join(directory, "screen.jpg"), payload.JPEG, 0600); err != nil {
				return result, err
			}
		}
	}
	return result, nil
}

// Kill only the nonce-named process belonging to this operation. Never use a
// package force-stop: the same APK may be running the task's VPN service.
func (l *Lab) stopUIProcess(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := l.Command(ctx, "shell", "pidof", name)
	if err != nil {
		return
	}
	for _, pid := range strings.Fields(string(out)) {
		if !regexp.MustCompile(`^[0-9]{1,10}$`).MatchString(pid) {
			continue
		}
		command, e := l.Command(ctx, "exec-out", "cat", "/proc/"+pid+"/cmdline")
		if e == nil && strings.SplitN(string(command), "\x00", 2)[0] == name {
			_, _ = l.Command(ctx, "shell", "kill", "-TERM", pid)
		}
	}
}
