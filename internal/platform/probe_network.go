package platform

import (
	"net"
	"strings"
)

func normalizeProbeListen(in *probeStartInput) error {
	if in.Listen == "" {
		in.Listen = "loopback"
	}
	if in.Listen != "loopback" && in.Listen != "lan" {
		return bad("探针 listen 须为 loopback 或 lan")
	}
	if in.Listen == "lan" && in.MapDevice {
		return bad("lan 监听供同一局域网设备直接访问，不需要 map_device；请将 map_device 设为 false")
	}
	return nil
}

// Loopback keeps the adb-reverse workflow; lan exposes the same controlled
// server on a private IPv4 so a real device on the same network can load the
// delivery page without any adb mapping.
func probeBindAddress(mode string) (string, error) {
	switch mode {
	case "", "loopback":
		return "127.0.0.1:0", nil
	case "lan":
		ip, err := hostLANIPv4()
		if err != nil {
			return "", err
		}
		return ip + ":0", nil
	default:
		return "", bad("探针 listen 须为 loopback 或 lan")
	}
}

func hostLANIPv4() (string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	for _, name := range []string{"en0", "en1", "en2", "wlan0", "wlan1", "eth0"} {
		for _, iface := range interfaces {
			if iface.Name != name || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, e := iface.Addrs()
			if e != nil {
				continue
			}
			if ip, ok := firstPrivateIPv4(addrs); ok {
				return ip, nil
			}
		}
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagPointToPoint != 0 {
			continue
		}
		if strings.HasPrefix(iface.Name, "docker") || strings.HasPrefix(iface.Name, "br-") || strings.HasPrefix(iface.Name, "veth") || strings.HasPrefix(iface.Name, "utun") || strings.HasPrefix(iface.Name, "awdl") || strings.HasPrefix(iface.Name, "llw") || strings.HasPrefix(iface.Name, "anpi") || strings.HasPrefix(iface.Name, "bridge") {
			continue
		}
		addrs, e := iface.Addrs()
		if e != nil {
			continue
		}
		if ip, ok := firstPrivateIPv4(addrs); ok {
			return ip, nil
		}
	}
	return "", bad("未找到可对外监听的局域网 IPv4 地址；真机须与宿主处于同一局域网")
}

func firstPrivateIPv4(addrs []net.Addr) (string, bool) {
	for _, addr := range addrs {
		network, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		ip := network.IP.To4()
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		if ip[0] == 10 || (ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31) || (ip[0] == 192 && ip[1] == 168) {
			return ip.String(), true
		}
	}
	return "", false
}
