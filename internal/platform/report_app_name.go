package platform

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"time"

	"baiz/internal/device"
)

// enrichReportApps completes the report's copy of the sample facts: the stored
// file's name and size, a display label, and the manifest profile for tasks
// that recorded their identity before profiles existed. The task record keeps
// what it stored.
func (rt *RuntimeIntegration) enrichReportApps(ctx context.Context, apps []TaskSampleIdentity) {
	tool := ""
	for _, id := range []string{"aapt2", "aapt"} {
		for _, item := range rt.Toolchain().Tools {
			if item.ID == id && item.Available && item.Path != "" {
				tool = item.Path
				break
			}
		}
		if tool != "" {
			break
		}
	}
	for i := range apps {
		app := &apps[i]
		if app.SHA256 == "" {
			continue
		}
		var sample Sample
		if err := rt.store.transaction(func(tx *sql.Tx) error { var e error; sample, e = get[Sample](tx, "sample", app.SampleID); return e }); err != nil || sample.SHA256 != app.SHA256 {
			continue
		}
		app.Name, app.Size = sample.Name, sample.Size
		path, err := rt.store.sampleFile(sample)
		verified := err == nil && stagedFileMatchesContext(ctx, filepath.Dir(path), filepath.Base(path), sample.Size, sample.SHA256)
		if verified && (app.Error != "" || app.Package == "" || app.Components == nil && app.MinSDK == 0 && app.TargetSDK == 0 && app.Permissions == 0) {
			if identity, e := device.ReadAPKIdentity(path); e == nil && (app.Package == "" || app.Package == identity.Package) {
				app.APKIdentity, app.Error = identity, ""
			}
		}
		if app.AppName != "" || app.Error != "" || app.Package == "" {
			continue
		}
		if verified && tool != "" {
			bounded, cancel := context.WithTimeout(ctx, 4*time.Second)
			name, _ := device.ReadAPKAppName(bounded, tool, path, app.Package)
			cancel()
			app.AppName = name
		}
		// Store downloads carry a catalog display name. Uploaded filenames and
		// capture-generated package/base.apk names are never treated as labels.
		if app.AppName == "" && sample.Source == "wandoujia" && sample.PackageName == app.Package && !strings.HasSuffix(strings.ToLower(sample.Name), ".apk") {
			app.AppName = strings.TrimSpace(sample.Name)
		}
	}
}

func reportApplicationName(app TaskSampleIdentity) string {
	if app.AppName != "" {
		return app.AppName
	}
	return app.Package
}
