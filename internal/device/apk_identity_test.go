package device

import (
	"archive/zip"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestAPKIdentityReadsTextBinaryAndRefusesDuplicateManifest(t *testing.T) {
	for _, test := range []struct {
		name               string
		raw                []byte
		count              int
		wantName, wantCode string
		bad                bool
	}{
		{"xml", []byte(`<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="com.baiz.test" android:versionName="8.3.1" android:versionCode="8031300"/>`), 1, "8.3.1", "8031300", false},
		{"binary", binaryManifest(), 1, "", "", false},
		{"duplicate", binaryManifest(), 2, "", "", true},
		{"long-code", []byte(`<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="com.baiz.test" android:versionCode="3" android:versionCodeMajor="1"/>`), 1, "", "4294967299", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "app.apk")
			f, _ := os.Create(path)
			z := zip.NewWriter(f)
			for i := 0; i < test.count; i++ {
				m, _ := z.Create("AndroidManifest.xml")
				m.Write(test.raw)
			}
			z.Close()
			f.Close()
			id, err := ReadAPKIdentity(path)
			if test.bad {
				if err == nil {
					t.Fatal("duplicate accepted")
				}
				return
			}
			if err != nil || id.Package != "com.baiz.test" || id.VersionName != test.wantName || id.VersionCode != test.wantCode {
				t.Fatal(id, err)
			}
		})
	}
}

func TestAPKIdentityReadsLiteralAppLabelWithoutGuessingResourceName(t *testing.T) {
	for _, label := range []string{"测试应用", "@string/app_name"} {
		path := filepath.Join(t.TempDir(), "fixture.apk")
		f, _ := os.Create(path)
		z := zip.NewWriter(f)
		m, _ := z.Create("AndroidManifest.xml")
		m.Write([]byte(`<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="com.fixture.app"><application android:label="` + label + `"/></manifest>`))
		z.Close()
		f.Close()
		identity, err := ReadAPKIdentity(path)
		if err != nil {
			t.Fatal(err)
		}
		want := "测试应用"
		if label[0] == '@' {
			want = ""
		}
		if identity.AppName != want {
			t.Fatal(identity)
		}
	}
}

func TestAPKIdentityCountsSdkPermissionsAndExportedComponents(t *testing.T) {
	const components = `<application>
		<activity android:name=".Public" android:exported="true"><intent-filter><action android:name="android.intent.action.VIEW"/></intent-filter></activity>
		<activity android:name=".Implicit"><intent-filter><action android:name="android.intent.action.VIEW"/></intent-filter></activity>
		<activity android:name=".Private" android:exported="false"><intent-filter/></activity>
		<activity android:name=".Hidden"/>
		<activity android:name=".Off" android:exported="true" android:enabled="false"/>
		<activity-alias android:name=".Alias" android:targetActivity=".Public" android:exported="true"/>
		<service android:name=".ImplicitService"><intent-filter><action android:name="com.baiz.test.ACTION"/></intent-filter></service>
		<receiver android:name=".ExportedReceiver" android:exported="true"/>
		<provider android:name="androidx.core.content.FileProvider" android:authorities="com.baiz.test.files"/>
	</application>`
	const permissions = `<uses-permission android:name="android.permission.INTERNET"/><uses-permission android:name="android.permission.CAMERA"/><uses-permission android:name="android.permission.INTERNET"/><uses-permission-sdk-23 android:name="android.permission.CAMERA"/>`
	for _, test := range []struct {
		name, sdk string
		target    int
		want      map[string]APKComponentCount
	}{
		{"modern", `<uses-sdk android:minSdkVersion="23" android:targetSdkVersion="30"/>`, 30, map[string]APKComponentCount{"activity": {3, 1}, "service": {1, 1}, "receiver": {1, 0}}},
		{"legacy-provider", `<uses-sdk android:minSdkVersion="9" android:targetSdkVersion="16"/>`, 16, map[string]APKComponentCount{"activity": {3, 1}, "service": {1, 1}, "receiver": {1, 0}, "provider": {1, 1}}},
		{"no-uses-sdk", ``, 0, map[string]APKComponentCount{"activity": {3, 1}, "service": {1, 1}, "receiver": {1, 0}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "profile.apk")
			f, _ := os.Create(path)
			z := zip.NewWriter(f)
			m, _ := z.Create("AndroidManifest.xml")
			m.Write([]byte(`<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="com.baiz.test" android:versionName="1.0" android:versionCode="1">` + test.sdk + permissions + components + `</manifest>`))
			z.Close()
			f.Close()
			identity, err := ReadAPKIdentity(path)
			if err != nil {
				t.Fatal(err)
			}
			if identity.TargetSDK != test.target || identity.Permissions != 2 || !reflect.DeepEqual(identity.Components, test.want) {
				t.Fatalf("target=%d permissions=%d components=%v", identity.TargetSDK, identity.Permissions, identity.Components)
			}
		})
	}
}
