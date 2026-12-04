package execution

import (
	"baiz/internal/host"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type bounded struct {
	mu        sync.Mutex
	text      []byte
	file      *os.File
	written   int64
	truncated bool
}

func (b *bounded) Write(v []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.text) < 32<<10 {
		n := min(len(v), (32<<10)-len(b.text))
		b.text = append(b.text, v[:n]...)
	}
	available := max(int64(0), (64<<20)-b.written)
	n := min(len(v), int(available))
	if n > 0 {
		count, err := b.file.Write(v[:n])
		b.written += int64(count)
		if err != nil {
			return count, err
		}
	}
	if n < len(v) {
		b.truncated = true
	}
	return len(v), nil
}
func Shell(ctx context.Context, root, command string, env []string, id string) (string, int, error) {
	if err := os.MkdirAll(filepath.Join(root, "artifacts", "commands"), 0700); err != nil {
		return "", -1, err
	}
	rel := filepath.Join("artifacts", "commands", id+".log")
	path, err := Path(root, rel)
	if err != nil {
		return "", -1, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", -1, err
	}
	defer f.Close()
	w := &bounded{file: f}
	cmd, closeShell, err := shellCommand(ctx, command)
	if err != nil {
		return "", -1, err
	}
	defer closeShell()
	cmd.Dir = root
	cmd.Env = host.SystemEnvironment(env)
	cmd.WaitDelay = time.Second
	cmd.Stdout = w
	cmd.Stderr = w
	err = host.Run(cmd)
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	note := ""
	if w.truncated {
		note = "\n[输出超过64MiB，归档已截断]"
	}
	return string(w.text) + note + fmt.Sprintf("\n[完整输出: %s; exit=%d]", rel, code), code, err
}

var _ io.Writer = (*bounded)(nil)
