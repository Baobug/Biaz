//go:build darwin || linux

package host

import (
	"context"
	"os/exec"
	"runtime"
)

func OpenExternal(ctx context.Context, target string) error {
	binary := "xdg-open"
	if runtime.GOOS == "darwin" {
		binary = "open"
	}
	return exec.CommandContext(ctx, binary, target).Run()
}
