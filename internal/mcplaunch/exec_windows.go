package mcplaunch

import (
	"baiz/internal/host"
	"context"
	"os"
	"os/exec"
)

func execute(binary string, args, env []string) error {
	cmd := exec.CommandContext(context.Background(), binary, args[1:]...)
	cmd.Env = host.SystemEnvironment(env)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return host.Run(cmd)
}
