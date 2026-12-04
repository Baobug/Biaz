package appidentity

import (
	"os"
	"path/filepath"
	"strings"
)

// New configuration uses BAIZ_. Existing deployments may keep BAIZ2_ aliases.
func Env(key string) string {
	name := strings.Replace(key, "BAIZ2_", "BAIZ_", 1)
	if value := os.Getenv(name); value != "" {
		return value
	}
	return os.Getenv(strings.Replace(name, "BAIZ_", "BAIZ2_", 1))
}

// Reuse historical session directories without moving or deleting their data.
func AgentDirectory(workspace string) string {
	if _, err := os.Lstat(filepath.Join(workspace, ".baiz2-agent")); err == nil {
		return ".baiz2-agent"
	}
	return ".baiz-agent"
}

func AgentHome(workspace string) string { return filepath.Join(workspace, AgentDirectory(workspace)) }
