package guard

import "testing"

func TestPowerShellLiteralReadsStayReadOnly(t *testing.T) {
	for _, command := range []string{`Get-Content 'C:\资料\file.txt'`, `Get-ChildItem 'C:\workspace'`, `Get-FileHash 'C:\file'`, `Get-Location`} {
		if !ReadOnlyCommand(command) {
			t.Fatal(command)
		}
	}
	for _, command := range []string{`Get-Content $(Remove-Item file)`, `Get-Content file; Remove-Item file`, `Get-Content file | Invoke-Expression`, `Get-Content "$(whoami)"`} {
		if ReadOnlyCommand(command) {
			t.Fatal("non-literal PowerShell accepted", command)
		}
	}
}
