package device

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestDeepLinksIncludesEntireFilterCrossProductAndPrivateBoundary(t *testing.T) {
	raw := []byte(`<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="com.baiz.test"><application><activity android:name=".Entry" android:exported="true"><intent-filter><action android:name="android.intent.action.VIEW"/><category android:name="android.intent.category.BROWSABLE"/><data android:scheme="one" android:host="a.test" android:port="443"/><data android:scheme="two" android:host="b.test"/><data android:host="*.example.test" android:pathPrefix="/open"/></intent-filter></activity><activity-alias android:name=".Private" android:exported="false"><intent-filter><action android:name="android.intent.action.VIEW"/><data android:scheme="private" android:host="only"/></intent-filter></activity-alias></application></manifest>`)
	events, err := decodeManifestEvents(raw)
	if err != nil {
		t.Fatal(err)
	}
	routes, err := manifestDeepLinks(events)
	if err != nil || len(routes) != 7 {
		t.Fatal(len(routes), err, routes)
	}
	seen := map[string]bool{}
	for _, r := range routes {
		if seen[r.ID] {
			t.Fatal("unstable duplicate IDs")
		}
		seen[r.ID] = true
		if r.Host == "a.test" && r.Port != "443" {
			t.Fatal("lost authority port")
		}
		if r.Component == "com.baiz.test.Entry" && (!r.Browsable || !r.View || r.Exported != "true" || r.Paths["pathPrefix"][0] != "/open") {
			t.Fatal(r)
		}
	}
	if routes[6].Exported != "false" || routes[6].Browsable {
		t.Fatal("private alias represented as external", routes[6])
	}
	path := filepath.Join(t.TempDir(), "fixture.apk")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	f, _ := z.Create("AndroidManifest.xml")
	f.Write(raw)
	z.Close()
	file.Close()
	fromAPK, err := APKDeepLinks(path)
	if err != nil || len(fromAPK) != 7 {
		t.Fatal(len(fromAPK), err)
	}
}

func TestDeepLinkBinaryManifestAndMalformedInput(t *testing.T) {
	if _, err := decodeManifestEvents(binaryManifest()); err != nil {
		t.Fatal("binary AXML not supported", err)
	}
	if _, err := decodeManifestEvents([]byte{3, 0, 8, 0, 255, 255, 255, 255}); err == nil {
		t.Fatal("malformed binary XML accepted")
	}
	if _, err := decodeManifestEvents([]byte(`<manifest><activity></manifest>`)); err == nil {
		t.Fatal("partial malformed XML accepted")
	}
}
