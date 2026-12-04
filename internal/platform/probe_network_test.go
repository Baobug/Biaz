package platform

import (
	"net"
	"strings"
	"testing"
)

func TestFirstPrivateIPv4OnlyReturnsRFC1918(t *testing.T) {
	network := func(ip string) net.Addr {
		return &net.IPNet{IP: net.ParseIP(ip)}
	}
	for _, tc := range []struct {
		addresses []net.Addr
		want      string
		found     bool
	}{
		{[]net.Addr{network("127.0.0.1"), network("169.254.10.2"), network("8.8.8.8")}, "", false},
		{[]net.Addr{network("8.8.8.8"), network("192.168.1.7")}, "192.168.1.7", true},
		{[]net.Addr{network("10.1.2.3")}, "10.1.2.3", true},
		{[]net.Addr{network("172.20.0.5")}, "172.20.0.5", true},
		{[]net.Addr{network("172.32.0.5")}, "", false},
	} {
		got, ok := firstPrivateIPv4(tc.addresses)
		if ok != tc.found || got != tc.want {
			t.Fatal(tc.addresses, got, ok)
		}
	}
}

func TestProbeListenModes(t *testing.T) {
	in := probeStartInput{}
	if err := normalizeProbeListen(&in); err != nil || in.Listen != "loopback" {
		t.Fatal(in.Listen, err)
	}
	if err := normalizeProbeListen(&probeStartInput{Listen: "wan"}); err == nil {
		t.Fatal("public listen mode accepted")
	}
	if err := normalizeProbeListen(&probeStartInput{Listen: "lan", MapDevice: true}); err == nil {
		t.Fatal("lan with adb reverse accepted")
	}
	in = probeStartInput{Listen: "lan"}
	if err := normalizeProbeListen(&in); err != nil {
		t.Fatal(err)
	}
	if bind, err := probeBindAddress("loopback"); err != nil || bind != "127.0.0.1:0" {
		t.Fatal(bind, err)
	}
	if _, err := probeBindAddress("wan"); err == nil {
		t.Fatal("invalid bind mode accepted")
	}
}

func TestProbeLANBindIsReachableOffLoopback(t *testing.T) {
	if _, err := hostLANIPv4(); err != nil {
		t.Skip(err)
	}
	address, err := probeBindAddress("lan")
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if strings.HasPrefix(listener.Addr().String(), "127.") || strings.HasPrefix(listener.Addr().String(), "[::1]") {
		t.Fatal("lan probe stayed on loopback", listener.Addr())
	}
}

func TestProbeOpenURLRequiresExactHostServedCase(t *testing.T) {
	caseURL := "http://127.0.0.1:9/route/case/delivery/www.bilibili.com/index.html"
	record := ProbeRecord{URL: "http://127.0.0.1:9/route/page", Cases: []ProbeCase{{ID: "delivery", Path: "/www.bilibili.com/index.html", URL: caseURL}}}
	if !probeOpenURL(record, caseURL) {
		t.Fatal("own case URL rejected")
	}
	for _, rejected := range []string{
		caseURL + "?next=1",
		record.URL,
		"http://127.0.0.1:10/route/case/delivery/www.bilibili.com/index.html",
		"https://127.0.0.1:9/route/case/delivery/www.bilibili.com/index.html",
		"http://user@127.0.0.1:9/route/case/delivery/www.bilibili.com/index.html",
		"javascript:alert(1)",
		"http://127.0.0.1:9/route/case/delivery/www.bilibili.com/other",
	} {
		if probeOpenURL(record, rejected) {
			t.Fatal("foreign URL accepted", rejected)
		}
	}
	plain := ProbeRecord{URL: "http://127.0.0.1:9/route/page"}
	if !probeOpenURL(plain, plain.URL) || probeOpenURL(plain, "http://127.0.0.1:9/route/other") {
		t.Fatal("plain page matching is not exact")
	}
}
