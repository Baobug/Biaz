package device

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

func validAppLabel(label string) string {
	label = strings.TrimSpace(label)
	if label == "" || strings.HasPrefix(label, "@") || strings.ContainsAny(label, "\x00\r\n") || !utf8.ValidString(label) || utf8.RuneCountInString(label) > 240 {
		return ""
	}
	return label
}

var badgingPackage = regexp.MustCompile(`(?m)^package: name='([^']+)'`)
var badgingLabel = regexp.MustCompile(`(?m)^(application-label(?:-[A-Za-z0-9-]+)?):'((?:\\.|[^'])*)'`)

func apkLabelFromBadging(raw []byte, expectedPackage string) (string, error) {
	match := badgingPackage.FindSubmatch(raw)
	if len(match) != 2 || string(match[1]) != expectedPackage {
		return "", fmt.Errorf("APK 应用标签的包名不匹配")
	}
	labels := map[string]string{}
	for _, m := range badgingLabel.FindAllSubmatch(raw, -1) {
		labels[string(m[1])] = validAppLabel(strings.NewReplacer(`\'`, "'", `\\`, `\`).Replace(string(m[2])))
	}
	for _, key := range []string{"application-label-zh-CN", "application-label-zh", "application-label"} {
		if labels[key] != "" {
			return labels[key], nil
		}
	}
	return "", nil
}

// aapt resolves resource-backed labels locally; no device or network is used.
func ReadAPKAppName(ctx context.Context, tool, path, expectedPackage string) (string, error) {
	if tool == "" {
		return "", nil
	}
	raw, err := (ExecRunner{}).RunOutput(ctx, tool, 512<<10, "dump", "badging", path)
	if err != nil {
		return "", err
	}
	return apkLabelFromBadging(raw, expectedPackage)
}
