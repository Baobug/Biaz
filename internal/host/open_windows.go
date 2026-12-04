package host

import (
	"context"
	"golang.org/x/sys/windows"
)

func OpenExternal(ctx context.Context, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("open")
	path, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, path, nil, nil, windows.SW_SHOWNORMAL)
}
