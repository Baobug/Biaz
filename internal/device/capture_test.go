package device

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCaptureRejectsInjectionAndUntrustedAPKPath(t *testing.T) {
	runner := newFakeRunner()
	m := NewManager(&memoryRegistry{}, Options{Runner: runner, Resolver: func(_, configured string) (string, error) { return "fake", nil }})
	defer m.Close()
	for _, pkg := range []string{"com.example;id", "com.example app", "com.test\nwhoami", "../../data"} {
		_, e := m.Capture(context.Background(), "emulator-5554", pkg, t.TempDir(), true, true)
		if e == nil {
			t.Fatal("invalid package accepted", pkg)
		}
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	for _, args := range runner.calls {
		if strings.Contains(strings.Join(args, " "), "root") {
			t.Fatal("capture rooted device")
		}
	}
}

type largeCaptureRunner struct {
	sizes       []int64
	stall, slow bool
	started     chan struct{}
}

func (f *largeCaptureRunner) Run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	key := strings.Join(args[2:], " ")
	switch {
	case key == "get-state":
		return []byte("device"), nil
	case strings.HasPrefix(key, "shell pm path "):
		var out strings.Builder
		for i := range f.sizes {
			fmt.Fprintf(&out, "package:/data/app/test/split%d.apk\n", i)
		}
		return []byte(out.String()), nil
	case strings.HasPrefix(key, "shell dumpsys package "):
		return []byte("synthetic package metadata"), nil
	case strings.HasPrefix(key, "shell stat "):
		var i int
		if _, err := fmt.Sscanf(filepath.Base(args[len(args)-1]), "split%d.apk", &i); err != nil {
			return nil, err
		}
		return []byte(strconv.FormatInt(f.sizes[i], 10)), nil
	case strings.HasPrefix(key, "pull "):
		if _, deadline := ctx.Deadline(); deadline {
			return nil, fmt.Errorf("active transfer has a fixed deadline")
		}
		var i int
		fmt.Sscanf(filepath.Base(args[len(args)-2]), "split%d.apk", &i)
		file, err := os.Create(args[len(args)-1])
		if err != nil {
			return nil, err
		}
		defer file.Close()
		if f.started != nil {
			close(f.started)
		}
		if f.stall {
			file.Write([]byte("partial"))
			<-ctx.Done()
			return nil, ctx.Err()
		}
		if f.slow {
			for j := 0; j < 16; j++ {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(25 * time.Millisecond):
					if _, err = file.Write([]byte("x")); err != nil {
						return nil, err
					}
				}
			}
		}
		return nil, file.Truncate(f.sizes[i])
	}
	return nil, fmt.Errorf("unexpected capture command: %s", key)
}
func largeCaptureManager(f *largeCaptureRunner, idle time.Duration) *Manager {
	return NewManager(&memoryRegistry{}, Options{Runner: f, CaptureIdleTimeout: idle, Resolver: func(string, string) (string, error) { return "fake-adb", nil }})
}
func TestCaptureHasNoAPKBatchOrSplitSizeLimits(t *testing.T) {
	for name, sizes := range map[string][]int64{"multi_gigabyte": {3 << 30, 3 << 30}, "batch": {60 << 20, 60 << 20, 60 << 20}, "many_splits": make([]int64, 30)} {
		t.Run(name, func(t *testing.T) {
			for i := range sizes {
				if sizes[i] == 0 {
					sizes[i] = 1
				}
			}
			f := &largeCaptureRunner{sizes: sizes}
			m := largeCaptureManager(f, time.Second)
			defer m.Close()
			result, err := m.Capture(context.Background(), "emulator-5554", "com.example.app", t.TempDir(), true, false)
			if err != nil || len(result.Warnings) != 0 || len(result.Files) != len(sizes)+1 {
				t.Fatal(result, err)
			}
		})
	}
}
func TestCaptureProgressExtendsTransferAndStallCleansPartialFile(t *testing.T) {
	for _, stall := range []bool{false, true} {
		t.Run(fmt.Sprint(stall), func(t *testing.T) {
			f := &largeCaptureRunner{sizes: []int64{1024}, stall: stall, slow: !stall}
			idle := 200 * time.Millisecond
			if stall {
				idle = 30 * time.Millisecond
			}
			m := largeCaptureManager(f, idle)
			defer m.Close()
			dir := t.TempDir()
			result, err := m.Capture(context.Background(), "emulator-5554", "com.example.app", dir, true, false)
			if err != nil {
				t.Fatal(err)
			}
			if stall {
				if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "无进展") {
					t.Fatal(result)
				}
				if _, err = os.Stat(filepath.Join(dir, "00-split0.apk")); !os.IsNotExist(err) {
					t.Fatal("incomplete transfer file remained", err)
				}
			} else if len(result.Warnings) != 0 || len(result.Files) != 2 {
				t.Fatal(result)
			}
		})
	}
}
func TestHostCloseCancelsUnlimitedCapture(t *testing.T) {
	f := &largeCaptureRunner{sizes: []int64{1 << 30}, stall: true, started: make(chan struct{})}
	m := largeCaptureManager(f, time.Minute)
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() {
		_, err := m.Capture(context.Background(), "emulator-5554", "com.example.app", dir, true, false)
		done <- err
	}()
	select {
	case <-f.started:
	case <-time.After(time.Second):
		t.Fatal("transfer did not start")
	}
	m.Close()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("transfer survived host shutdown")
	}
	if _, err := os.Stat(filepath.Join(dir, "00-split0.apk")); !os.IsNotExist(err) {
		t.Fatal("partial APK remained after shutdown", err)
	}
}
