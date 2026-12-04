//go:build darwin || linux

package mcplaunch

import "syscall"

func execute(binary string, args, env []string) error { return syscall.Exec(binary, args, env) }
