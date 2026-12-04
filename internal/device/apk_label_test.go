package device

import "testing"

func TestAPKLabelPrefersChineseAndChecksPackage(t *testing.T) {
	raw := []byte("package: name='com.fixture.app' versionCode='1'\napplication-label:'Fixture'\napplication-label-zh:'中文应用'\napplication-label-zh-CN:'测试 App'\n")
	name, err := apkLabelFromBadging(raw, "com.fixture.app")
	if err != nil || name != "测试 App" {
		t.Fatal(name, err)
	}
	if _, err := apkLabelFromBadging(raw, "com.other.app"); err == nil {
		t.Fatal("wrong app label accepted")
	}
	if validAppLabel("@resource:0x7f010001") != "" || validAppLabel("bad\nlabel") != "" {
		t.Fatal("resource id or control text used as app name")
	}
}
