//go:build darwin || linux

package execution

import (
	"context"
	"os"
	"os/exec"
)

func shellCommand(ctx context.Context, command string) (*exec.Cmd, func(), error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	wrapper := `(read ignored <&3; kill -TERM 0) &
watcher=$!
/bin/sh -c "$1"
status=$?
kill "$watcher" 2>/dev/null
wait "$watcher" 2>/dev/null
exit "$status"`
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", wrapper, "baiz-shell", command)
	cmd.ExtraFiles = []*os.File{read}
	return cmd, func() { read.Close(); write.Close() }, nil
}
