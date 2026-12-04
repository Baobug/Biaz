// Package mcplaunch applies a single MCP server's private environment before
// replacing the launcher process. Values travel through env, never config.toml.
package mcplaunch

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
)

const Prefix = "BAIZ_MCP_ENV_"
const legacyPrefix = "BAIZ2_MCP_ENV_"

func Environment(key string, inherited []string) ([]string, error) {
	if !(strings.HasPrefix(key, Prefix) && len(key) > len(Prefix) || strings.HasPrefix(key, legacyPrefix) && len(key) > len(legacyPrefix)) {
		return nil, fmt.Errorf("MCP 环境变量引用无效")
	}
	values := map[string]string{}
	var raw string
	for _, item := range inherited {
		name, value, _ := strings.Cut(item, "=")
		if name == key {
			raw = value
		}
	}
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, fmt.Errorf("MCP 环境变量不可用")
	}
	// The server receives its own named values and ordinary process settings;
	// it does not need another MCP's envelope or Baiz session credentials.
	env := []string{}
	for _, item := range inherited {
		name, _, _ := strings.Cut(item, "=")
		if !strings.HasPrefix(name, "BAIZ2_") && !strings.HasPrefix(name, "BAIZ_") {
			if _, replaced := values[name]; !replaced {
				env = append(env, item)
			}
		}
	}
	names := make([]string, 0, len(values))
	for name, value := range values {
		if name == "" || strings.ContainsAny(name, "=\x00") || strings.ContainsRune(value, 0) || strings.HasPrefix(name, "BAIZ2_") || strings.HasPrefix(name, "BAIZ_") {
			return nil, fmt.Errorf("MCP 环境变量内容无效")
		}
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		env = append(env, name+"="+values[name])
	}
	return env, nil
}

func Run(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("mcp-exec 需要环境变量引用与可执行程序")
	}
	env, err := Environment(args[0], os.Environ())
	if err != nil {
		return err
	}
	binary, err := exec.LookPath(args[1])
	if err != nil {
		return fmt.Errorf("MCP 程序不可用: %w", err)
	}
	return execute(binary, args[1:], env)
}
