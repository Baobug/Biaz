package device

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type Application struct {
	Package string `json:"package"`
	Name    string `json:"name"`
}

// ListApplications keeps package identifiers authoritative. The optional
// companion lookup enriches them with labels without launching any target app.
func (m *Manager) ListApplications(parent context.Context, serial string) ([]Application, string, error) {
	ctx, cancel := m.operationContext(parent, 20*time.Second)
	defer cancel()
	packages, err := m.ListPackages(ctx, serial)
	if err != nil {
		return nil, "", err
	}
	apps := make([]Application, 0, len(packages))
	for _, pkg := range packages {
		apps = append(apps, Application{Package: pkg, Name: pkg})
	}
	if len(apps) == 0 {
		return apps, "", nil
	}
	labels, err := m.applicationLabels(ctx, serial)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return apps, "应用名称暂不可用，当前显示包名；请等待设备助手准备完成后刷新。", nil
	}
	for i := range apps {
		if name := strings.TrimSpace(labels[apps[i].Package]); name != "" {
			apps[i].Name = name
		}
	}
	return apps, "", nil
}

func (m *Manager) applicationLabels(ctx context.Context, serial string) (map[string]string, error) {
	binary, err := m.resolve("adb")
	if err != nil {
		return nil, err
	}
	lab := &Lab{manager: m, binary: binary, Serial: serial}
	path, err := lab.CompanionPath(ctx)
	if err != nil {
		return nil, err
	}
	args := []string{"-s", serial, "shell", "CLASSPATH=" + path, "app_process", "/system/bin", "--nice-name=baiz-app-catalog", "com.baiz.capture.AppCatalog"}
	var out []byte
	if runner, ok := m.options.Runner.(interface {
		RunOutput(context.Context, string, int, ...string) ([]byte, error)
	}); ok {
		out, err = runner.RunOutput(ctx, binary, 4<<20, args...)
	} else {
		out, err = m.options.Runner.Run(ctx, binary, args...)
	}
	if err != nil {
		return nil, err
	}
	var rows []Application
	found := false
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, "baiz_apps=") {
			continue
		}
		if found {
			return nil, fmt.Errorf("重复的应用名称响应")
		}
		found = true
		if err = json.Unmarshal([]byte(strings.TrimPrefix(line, "baiz_apps=")), &rows); err != nil {
			return nil, err
		}
	}
	if !found {
		return nil, fmt.Errorf("设备助手未返回应用名称")
	}
	labels := map[string]string{}
	for _, app := range rows {
		if !packagePattern.MatchString(app.Package) || len(app.Name) > 4096 || strings.ContainsAny(app.Name, "\x00\r\n") {
			continue
		}
		labels[app.Package] = app.Name
	}
	return labels, nil
}
