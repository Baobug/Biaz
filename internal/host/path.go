package host

import (
	"fmt"
	"runtime"
	"strings"
)

func ValidateComponent(name string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	return ValidateWindowsComponent(name)
}
func ValidateWindowsComponent(name string) error {
	if name == "" || name == "." {
		return nil
	}
	if strings.TrimRight(name, " .") != name || strings.ContainsAny(name, `<>:"/\|?*`) || strings.ContainsRune(name, 0) {
		return fmt.Errorf("invalid Windows path component")
	}
	for _, r := range name {
		if r < 32 {
			return fmt.Errorf("path contains control characters")
		}
	}
	stem := strings.ToUpper(strings.SplitN(name, ".", 2)[0])
	if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" || stem == "CONIN$" || stem == "CONOUT$" || len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
		return fmt.Errorf("reserved Windows device path")
	}
	return nil
}
func PrivateComponent(part string) bool {
	if runtime.GOOS == "windows" {
		part = strings.ToLower(part)
	}
	return part == ".git" || part == ".baiz-agent" || part == ".baiz2-agent"
}
