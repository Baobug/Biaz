package platform

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/binary"
	"fmt"
	"io"
	"strings"

	"baiz/internal/device"
)

var abiDirectories = map[string]bool{"armeabi": true, "armeabi-v7a": true, "arm64-v8a": true, "x86": true, "x86_64": true}

// Filenames and stub classes are clues, not a confirmed packer verdict.
var packedSO = []struct{ prefix, label string }{
	{"libjiagu", "360 加固"},
	{"libDexHelper", "DexHelper 加固"},
	{"libdexjni", "DexHelper 加固"},
	{"libsecexe", "梆梆加固"},
	{"libsecmain", "梆梆加固"},
	{"libsecshell", "梆梆加固"},
	{"libshella", "腾讯乐固"},
	{"libshellx", "腾讯乐固"},
	{"libtosprotection", "腾讯御安全"},
}

var packedAssets = []struct{ prefix, label string }{
	{"assets/ijiami.dat", "爱加密"},
	{"assets/libjiagu", "360 加固"},
	{"assets/libDexHelper", "DexHelper 加固"},
}

var manifestTokens = []struct{ token, label string }{
	{"com.secneo", "梆梆 SecNeo"},
	{"com.stub.StubApp", "360 加固存根"},
	{"StubApp", "加固存根"},
	{"AppZygote", "加固存根"},
	{"IsoService", "加固服务"},
}

func needsPackingCheck(task Task) bool {
	if task.Discovery != nil {
		return false
	}
	return task.Mode == "native" && !task.PackingChecked && task.PackingReview == "" && len(taskSampleIDs(task)) > 0 && (task.Status == "draft" || task.Status == "cancelled" && task.StartedAt == "")
}

type packingCheck struct {
	inspected         bool
	review, framework string
}

func (s *Store) queueAdmission(taskID string, enqueue func(*sql.Tx, Task) error) error {
	check, err := s.samplePackingReview(taskID)
	if err != nil {
		return err
	}
	var blocked bool
	err = s.transaction(func(tx *sql.Tx) error {
		task, err := get[Task](tx, "task", taskID)
		if err != nil {
			return err
		}
		if _, _, err = contextInTx(tx, task.ProjectID, task.ID, true); err != nil {
			return err
		}
		check.apply(&task)
		if task.PackingReview != "" {
			blocked = true
			return save(tx, "task", task.ID, task)
		}
		return enqueue(tx, task)
	})
	if err == nil && blocked {
		return conflict("任务发现加固标记，未入队；请在任务详情确认")
	}
	return err
}

func (check packingCheck) apply(task *Task) {
	if !check.inspected || !needsPackingCheck(*task) {
		return
	}
	task.PackingChecked = true
	if check.review != "" {
		task.PackingReview = check.review
		setTaskStatus(task, "paused")
		event(task, "packing_review", "发现疑似加固标记，未入队："+check.review)
	} else if check.framework != "" {
		event(task, "packing_framework", "识别为"+check.framework+"，业务代码不在 dex，跳过脱壳检测，按原包继续。")
	}
}

func (s *Store) samplePackingReview(taskID string) (packingCheck, error) {
	var samples []Sample
	err := s.transaction(func(tx *sql.Tx) error {
		task, err := get[Task](tx, "task", taskID)
		if err != nil || !needsPackingCheck(task) {
			return err
		}
		for _, sampleID := range taskSampleIDs(task) {
			sample, err := get[Sample](tx, "sample", sampleID)
			if err != nil {
				return err
			}
			samples = append(samples, sample)
		}
		return nil
	})
	if err != nil {
		return packingCheck{}, err
	}
	var matches, carriers []string
	for _, sample := range samples {
		if path, err := s.sampleFile(sample); err == nil {
			if marker, carrier := packingReview(path); marker != "" || carrier != "" {
				if marker != "" {
					matches = append(matches, sample.ID+" · "+marker)
				}
				if carrier != "" {
					carriers = append(carriers, sample.ID+" · "+carrier)
				}
			}
		}
	}
	return packingCheck{inspected: len(samples) > 0, review: strings.Join(matches, "；"), framework: strings.Join(carriers, "；")}, nil
}

// packingReview reports packer signals and, separately, carrier frameworks
// whose business logic does not live in dex. A carrier suppresses unpacking.
func packingReview(path string) (review, framework string) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return "", ""
	}
	defer archive.Close()
	names := make(map[string]bool, len(archive.File))
	for _, member := range archive.File {
		names[member.Name] = true
	}
	if carrier := frameworkCarrier(names); carrier != "" {
		return "", carrier
	}
	signals := []string{}
	seen := map[string]bool{}
	add := func(label, detail string) {
		if seen[label] {
			return
		}
		seen[label] = true
		signals = append(signals, label+"："+detail)
	}
	for _, member := range archive.File {
		parts := strings.Split(member.Name, "/")
		base := parts[len(parts)-1]
		if len(parts) == 3 && parts[0] == "lib" && abiDirectories[parts[1]] {
			for _, signal := range packedSO {
				if strings.HasPrefix(base, signal.prefix) {
					add(signal.label, member.Name)
				}
			}
		}
		for _, signal := range packedAssets {
			if strings.HasPrefix(member.Name, signal.prefix) {
				add(signal.label, member.Name)
			}
		}
	}
	if names["assets/meta-data/manifest.mf"] && names["assets/meta-data/rsa.pub"] && names["assets/meta-data/rsa.sig"] {
		add("加固资源", "assets/meta-data（manifest.mf/rsa.pub/rsa.sig）")
	}
	for label, detail := range manifestPackingSignals(path) {
		add(label, detail)
	}
	if detail := dexStubSignal(archive); detail != "" {
		add("DEX 存根", detail)
	}
	return strings.Join(signals, "、"), ""
}

func frameworkCarrier(names map[string]bool) string {
	hasPrefix := func(prefix string) bool {
		for name := range names {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		}
		return false
	}
	hasBase := func(prefixes ...string) bool {
		for name := range names {
			base := name
			if index := strings.LastIndex(name, "/"); index >= 0 {
				base = name[index+1:]
			}
			for _, prefix := range prefixes {
				if base == prefix || strings.HasPrefix(base, prefix) {
					return true
				}
			}
		}
		return false
	}
	switch {
	case hasPrefix("assemblies/") && hasBase("libmonodroid.so", "libmonosgen-2.0.so"):
		return "Xamarin 载体（assemblies + libmonodroid.so），业务代码不在 dex"
	case hasBase("libflutter.so") && hasPrefix("assets/flutter_assets/"):
		return "Flutter 载体（libflutter.so + flutter_assets），业务代码不在 dex"
	case names["assets/index.android.bundle"] && hasBase("libhermes", "libjsc", "libreactnativejni.so"):
		return "React Native 载体（index.android.bundle + Hermes/JSC），业务代码不在 dex"
	}
	return ""
}

func manifestPackingSignals(path string) map[string]string {
	signals := map[string]string{}
	raw, err := device.ReadAPKManifest(path)
	if err != nil {
		return signals
	}
	if class, e := device.APKApplicationClass(raw); e == nil && class != "" {
		for _, token := range manifestTokens {
			if strings.Contains(class, token.token) {
				signals[token.label] = "Manifest application " + class
			}
		}
	}
	for _, token := range manifestTokens {
		if bytes.Contains(raw, []byte(token.token)) || bytes.Contains(raw, utf16LE(token.token)) {
			signals[token.label] = "Manifest 含 " + token.token
		}
	}
	return signals
}

func utf16LE(value string) []byte {
	out := make([]byte, 0, len(value)*2)
	for _, r := range value {
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}

// A tiny dex made of shell classes is a strong sign the real classes are
// decrypted at runtime; large-but-classless packages are the usual pattern.
func dexStubSignal(archive *zip.ReadCloser) string {
	var classes, total uint64
	files := 0
	for _, member := range archive.File {
		if strings.Contains(member.Name, "/") || !strings.HasPrefix(member.Name, "classes") || !strings.HasSuffix(member.Name, ".dex") {
			continue
		}
		files++
		total += member.UncompressedSize64
		in, err := member.Open()
		if err != nil {
			continue
		}
		header := make([]byte, 112)
		n, _ := io.ReadFull(in, header)
		in.Close()
		if n < 112 || string(header[:4]) != "dex\n" {
			continue
		}
		classes += uint64(binary.LittleEndian.Uint32(header[96:100]))
	}
	if files == 0 || classes == 0 || classes >= 200 || total <= 1<<20 {
		return ""
	}
	return fmt.Sprintf("%d 个 classes*.dex 共 %d 个类 / %.1f MB", files, classes, float64(total)/(1<<20))
}
