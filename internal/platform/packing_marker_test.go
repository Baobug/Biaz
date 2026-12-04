package platform

import (
	"archive/zip"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writePackingFixture(t *testing.T, entries map[string][]byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.apk")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	for name, content := range entries {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func packingDex(classes int, size int) []byte {
	data := make([]byte, size)
	copy(data, "dex\n035\x00")
	binary.LittleEndian.PutUint32(data[32:36], uint32(len(data)))
	binary.LittleEndian.PutUint32(data[36:40], 112)
	binary.LittleEndian.PutUint32(data[40:44], 0x12345678)
	binary.LittleEndian.PutUint32(data[96:100], uint32(classes))
	return data
}

func TestPackingReviewDetectsFingerprintsAndSuppressesCarriers(t *testing.T) {
	normal := map[string][]byte{"AndroidManifest.xml": []byte("manifest"), "classes.dex": packingDex(1200, 4096)}
	for _, tc := range []struct {
		name        string
		entries     map[string][]byte
		wantReview  string
		wantCarrier string
	}{
		{"normal", normal, "", ""},
		{"packer_so", map[string][]byte{"lib/arm64-v8a/libjiagu.so": []byte("x")}, "360 加固", ""},
		{"packer_asset", map[string][]byte{"assets/ijiami.dat": []byte("x")}, "爱加密", ""},
		{"packer_metadata", map[string][]byte{"assets/meta-data/manifest.mf": []byte("x"), "assets/meta-data/rsa.pub": []byte("x"), "assets/meta-data/rsa.sig": []byte("x")}, "加固资源", ""},
		{"manifest_stub", map[string][]byte{"AndroidManifest.xml": []byte("binary com.stub.StubApp text")}, "加固存根", ""},
		{"dex_stub", map[string][]byte{"classes.dex": packingDex(32, 2<<20)}, "DEX 存根", ""},
		{"large_real_dex", map[string][]byte{"classes.dex": packingDex(600, 2<<20)}, "", ""},
		{"flutter_carrier_wins", map[string][]byte{"lib/arm64-v8a/libflutter.so": []byte("x"), "assets/flutter_assets/AssetManifest.json": []byte("{}"), "lib/arm64-v8a/libjiagu.so": []byte("x")}, "", "Flutter"},
		{"xamarin_carrier", map[string][]byte{"assemblies/assemblies.blob": []byte("x"), "lib/arm64-v8a/libmonodroid.so": []byte("x")}, "", "Xamarin"},
		{"react_native_carrier", map[string][]byte{"assets/index.android.bundle": []byte("x"), "lib/arm64-v8a/libhermes.so": []byte("x")}, "", "React Native"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			review, carrier := packingReview(writePackingFixture(t, tc.entries))
			if !strings.Contains(review, tc.wantReview) || review == "" && tc.wantReview != "" || tc.wantReview == "" && review != "" {
				t.Fatalf("review=%q want %q", review, tc.wantReview)
			}
			if !strings.Contains(carrier, tc.wantCarrier) || carrier == "" && tc.wantCarrier != "" || tc.wantCarrier == "" && carrier != "" {
				t.Fatalf("carrier=%q want %q", carrier, tc.wantCarrier)
			}
		})
	}
}

func packedDraft(t *testing.T) (*Store, Task) {
	t.Helper()
	store := testStore(t)
	project := executionProject(t, store, testProject(t, store))
	saveProvider(t, store)
	sample := sampleInputFixture(t, store, "packing-fixture")
	path, err := store.sampleFile(sample)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	if _, err := archive.Create("lib/arm64-v8a/libjiagu.so"); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	task, err := store.CreateTaskWithOptions(project.ID, "加固确认", "reverse", "sample:"+sample.ID, "只读", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	return store, task
}

func TestPackingReviewRequiresDecision(t *testing.T) {
	store, task := packedDraft(t)
	paused, err := store.Action(task.ID, "start")
	if err != nil || paused.Status != "paused" || paused.PackingReview == "" {
		t.Fatalf("status=%s review=%q err=%v", paused.Status, paused.PackingReview, err)
	}
	if _, err = store.Action(task.ID, "resume"); err == nil {
		t.Fatal("resume bypassed decision")
	}
	continued, err := store.Action(task.ID, "review-original")
	if err != nil || continued.PackingReview != "" || continued.Status == "paused" {
		t.Fatalf("decision: status=%s err=%v", continued.Status, err)
	}
	if _, err = store.Action(task.ID, "review-original"); err == nil {
		t.Fatal("accepted stale decision")
	}
}

func TestPackingGateQueueEntryPoints(t *testing.T) {
	for _, entry := range []string{"task", "module", "plan", "layout", "cancelled"} {
		t.Run(entry, func(t *testing.T) {
			store, task := packedDraft(t)
			var err error
			switch entry {
			case "cancelled":
				if _, err = store.Action(task.ID, "cancel"); err != nil {
					t.Fatal(err)
				}
				fallthrough
			case "task":
				_, err = store.EnqueueTask(task.ID, "")
			case "module":
				err = store.EnqueueModule(task.ID, "reverse", "")
			default:
				other := testTask(t, store, testProject(t, store), "backend")
				queue, e := store.TaskQueue()
				if e != nil {
					t.Fatal(e)
				}
				_, err = store.applyQueuePlan(QueuePlanInput{Revision: queue.Revision, Mode: "serial", Stages: [][]string{{other.ID}, {task.ID}}}, entry == "layout")
				after, e := store.Task(other.ID)
				if e != nil || after.Status != other.Status || after.Scheduling != nil {
					t.Fatalf("partially applied plan: status=%s err=%v", after.Status, e)
				}
			}
			if err == nil || !strings.Contains(err.Error(), "加固标记") {
				t.Fatalf("unexpected queue result: %v", err)
			}
			after, e := store.Task(task.ID)
			if e != nil || after.Status != "paused" || after.PackingReview == "" {
				t.Fatalf("missing decision: status=%s err=%v", after.Status, e)
			}
			queue, e := store.TaskQueue()
			if e != nil || len(queue.Running)+len(queue.Waiting) != 0 {
				t.Fatalf("unexpected queue rows: %+v %v", queue, e)
			}
		})
	}
}
