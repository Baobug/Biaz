package device

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// SetRoot shares the Lab's serial lock; acquiring Manager.SetRoot here would
// deadlock. The same live emulator and uid checks apply to both entry points.
func (l *Lab) SetRoot(ctx context.Context, unroot bool) error {
	job, cancel := l.manager.operationContext(ctx, l.manager.options.RootTimeout)
	defer cancel()
	_, err := l.manager.setRoot(job, l.Serial, unroot)
	return err
}

type VPNPermissionLease struct {
	Original string `json:"original"`
}

var vpnMode = regexp.MustCompile(`(?m)^\s*ACTIVATE_VPN:\s*(allow|ignore|deny|default|foreground)(?:;|\s|$)`)
var vpnUnset = regexp.MustCompile(`^No operations\.?\s*(?:Default mode:\s*(?:allow|ignore|deny|default|foreground))?$`)
var vpnOwner = regexp.MustCompile(`(?m)^\s*0:\s*(\S[^\r\n]*)`)

func (l *Lab) vpnPermission(ctx context.Context) (string, error) {
	out, err := l.Command(ctx, "shell", "cmd", "appops", "get", "--user", "0", "com.baiz.capture", "ACTIVATE_VPN")
	if err != nil {
		return "", fmt.Errorf("无法读取采集组件 VPN 授权")
	}
	text := strings.TrimSpace(string(out))
	if strings.Contains(text, "Uid mode:") {
		return "", fmt.Errorf("VPN 授权存在 UID 级覆盖，请手动确认，不修改已有配置")
	}
	if vpnUnset.MatchString(text) {
		return "default", nil
	}
	if match := vpnMode.FindStringSubmatch(text); len(match) == 2 {
		return match[1], nil
	}
	return "", fmt.Errorf("无法识别 VPN 授权状态，未覆盖原配置")
}

// PlanVPNPermission is read-only. Persist the returned lease before applying it.
// Real devices retain Android's normal user-consent flow.
func (l *Lab) PlanVPNPermission(ctx context.Context) (*VPNPermissionLease, error) {
	if !l.Emulator {
		return nil, fmt.Errorf("真实设备需要在设备上确认 VPN 授权")
	}
	user, err := l.Command(ctx, "shell", "am", "get-current-user")
	if err != nil || strings.TrimSpace(string(user)) != "0" {
		return nil, fmt.Errorf("仅自动准备模拟器主用户，其他用户需手动确认 VPN")
	}
	owners, err := l.Command(ctx, "shell", "dumpsys", "vpn_management")
	if err != nil || !strings.Contains(string(owners), "VPNs:") {
		return nil, fmt.Errorf("无法核对已有 VPN，未自动替换设备通道")
	}
	if match := vpnOwner.FindStringSubmatch(string(owners)); len(match) == 2 {
		owner := strings.TrimSpace(match[1])
		if owner != "com.baiz.capture" && owner != "[Legacy VPN]" {
			return nil, fmt.Errorf("设备已有其他 VPN 配置，未替换；请先在设备页处理")
		}
		if owner == "[Legacy VPN]" {
			out, err := l.Command(ctx, "shell", "dumpsys", "connectivity")
			if err != nil || strings.Contains(string(out), "Transports: VPN") || strings.Contains(string(out), "type: VPN") {
				return nil, fmt.Errorf("设备已有 VPN 或无法核对连接，未替换")
			}
		}
	}
	mode, err := l.vpnPermission(ctx)
	if err != nil || mode == "allow" {
		return nil, err // Existing user authorization is never revoked on cleanup.
	}
	return &VPNPermissionLease{Original: mode}, nil
}

func validVPNLease(lease *VPNPermissionLease) bool {
	if lease == nil {
		return false
	}
	switch lease.Original {
	case "default", "ignore", "deny", "foreground":
		return true
	}
	return false
}

func (l *Lab) ApplyVPNPermission(ctx context.Context, lease *VPNPermissionLease) error {
	if !l.Emulator || !validVPNLease(lease) {
		return fmt.Errorf("VPN 授权恢复记录无效")
	}
	mode, err := l.vpnPermission(ctx)
	if err == nil && mode == "allow" {
		return nil // Resume a persisted lease after the grant already succeeded.
	}
	if err != nil || mode != lease.Original {
		return fmt.Errorf("VPN 授权在准备后已改变，未覆盖")
	}
	if _, err = l.Command(ctx, "shell", "cmd", "appops", "set", "--user", "0", "com.baiz.capture", "ACTIVATE_VPN", "allow"); err != nil {
		return fmt.Errorf("模拟器自动 VPN 授权失败")
	}
	mode, err = l.vpnPermission(ctx)
	if err != nil || mode != "allow" {
		return fmt.Errorf("模拟器 VPN 授权未生效")
	}
	return nil
}

func (l *Lab) RestoreVPNPermission(ctx context.Context, lease *VPNPermissionLease) error {
	if !l.Emulator || !validVPNLease(lease) {
		return fmt.Errorf("VPN 授权恢复记录无效")
	}
	mode, err := l.vpnPermission(ctx)
	if err != nil {
		return err
	}
	if mode == lease.Original {
		return nil
	}
	if mode != "allow" {
		return fmt.Errorf("VPN 授权已被其他操作修改，保留恢复记录")
	}
	if _, err = l.Command(ctx, "shell", "cmd", "appops", "set", "--user", "0", "com.baiz.capture", "ACTIVATE_VPN", lease.Original); err != nil {
		return fmt.Errorf("恢复 VPN 授权失败")
	}
	mode, err = l.vpnPermission(ctx)
	if err != nil || mode != lease.Original {
		return fmt.Errorf("VPN 授权恢复未确认")
	}
	return nil
}
