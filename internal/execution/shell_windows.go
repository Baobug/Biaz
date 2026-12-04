package execution

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"os/exec"
	"unicode/utf16"
)

func shellCommand(ctx context.Context, command string) (*exec.Cmd, func(), error) {
	shell, err := exec.LookPath("pwsh.exe")
	if err != nil {
		shell, err = exec.LookPath("powershell.exe")
	}
	if err != nil {
		return nil, nil, err
	}
	script := `$ErrorActionPreference='Stop'; [Console]::InputEncoding = New-Object System.Text.UTF8Encoding($false); [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false); $OutputEncoding=[Console]::OutputEncoding; $global:LASTEXITCODE=0; try { & {` + "\n" + command + "\n" + `}; if (-not $?) {exit 1}; exit $LASTEXITCODE } catch { [Console]::Error.WriteLine($_.ToString()); exit 1 }`
	units := utf16.Encode([]rune(script))
	raw := make([]byte, len(units)*2)
	for i, v := range units {
		binary.LittleEndian.PutUint16(raw[2*i:], v)
	}
	return exec.CommandContext(ctx, shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(raw)), func() {}, nil
}
