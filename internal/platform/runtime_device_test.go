package platform

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"baiz/internal/device"
)

type labRunner struct {
	mapping string
	status  string
	calls   []string
}

func (f *labRunner) Run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	key := strings.Join(args, " ")
	f.calls = append(f.calls, key)
	if strings.HasSuffix(key, "get-state") {
		return []byte("device\n"), nil
	}
	if strings.Contains(key, "ControlReceiver") {
		status := f.status
		if status == "" {
			status = "BAIZ2_STOPPED"
		}
		return []byte(`Broadcast completed: result=0, data="` + status + `"`), nil
	}
	if strings.Contains(key, "reverse --list") {
		return []byte(f.mapping), nil
	}
	return []byte("OK\n"), nil
}
func TestDeviceJournalEncryptedAndRestoresOnlyOwnedMapping(t *testing.T) {
	for _, test := range []struct {
		name, mapping string
		bound, ok     bool
	}{{"owned", "test tcp:41001 tcp:41002\n", true, true}, {"changed", "test tcp:41001 tcp:49999\n", true, false}, {"uncertain", "test tcp:41001 tcp:41002\n", false, false}, {"already_removed", "", true, true}} {
		t.Run(test.name, func(t *testing.T) {
			s := testStore(t)
			p := executionProject(t, s, testProject(t, s))
			runner := &labRunner{mapping: test.mapping}
			di, e := NewDeviceIntegration(s, "fake-adb", "", device.Options{Runner: runner, Resolver: func(_, configured string) (string, error) { return configured, nil }})
			if e != nil {
				t.Fatal(e)
			}
			defer di.Close()
			rt := NewRuntimeIntegration(s, "fake")
			rt.devices = di
			j := deviceJournal{Serial: p.DeviceSerial, Token: "synthetic-private-device-token", Config: "synthetic-private-config", Remote: "tcp:41001", Local: "tcp:41002", MappingEstablished: test.bound}
			if e = rt.journal(p.DeviceSerial, &j); e != nil {
				t.Fatal(e)
			}
			var raw string
			s.transaction(func(tx *sql.Tx) error {
				return tx.QueryRow("SELECT body FROM records WHERE kind='device_journal'").Scan(&raw)
			})
			if strings.Contains(raw, j.Token) || strings.Contains(raw, j.Config) {
				t.Fatal("journal secret stored in clear")
			}
			lab, e := di.manager.AcquireLab(context.Background(), p.DeviceSerial)
			if e != nil {
				t.Fatal(e)
			}
			defer lab.Close()
			ctx, stop := context.WithTimeout(context.Background(), 10*time.Millisecond)
			defer stop()
			if other, e := di.manager.AcquireLab(ctx, p.DeviceSerial); e == nil {
				other.Close()
				t.Fatal("device lease not held")
			}
			e = rt.restoreDevice(context.Background(), lab)
			if (e == nil) != test.ok {
				t.Fatal("unexpected restore", e)
			}
			pending, e := rt.loadJournal(p.DeviceSerial)
			if e != nil {
				t.Fatal(e)
			}
			if test.ok && pending != nil || !test.ok && pending == nil {
				t.Fatal("recovery journal lost or retained incorrectly")
			}
			for _, call := range runner.calls {
				if strings.Contains(call, "--remove") && !test.ok {
					t.Fatal("removed foreign/uncertain mapping", call)
				}
				if strings.Contains(call, "remove-all") || strings.Contains(call, "settings put") {
					t.Fatal("global device mutation", call)
				}
			}
		})
	}
}

func TestDeviceRestoreDoesNotClaimSuccessForAnotherSession(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	runner := &labRunner{mapping: "test tcp:41001 tcp:41002\n", status: "BAIZ2_OTHER"}
	di, e := NewDeviceIntegration(s, "fake-adb", "", device.Options{Runner: runner, Resolver: func(_, configured string) (string, error) { return configured, nil }})
	if e != nil {
		t.Fatal(e)
	}
	defer di.Close()
	rt := NewRuntimeIntegration(s, "fake")
	j := deviceJournal{Serial: p.DeviceSerial, Config: "private-config", Remote: "tcp:41001", Local: "tcp:41002", RunID: "previous", MappingEstablished: true}
	if e = rt.journal(p.DeviceSerial, &j); e != nil {
		t.Fatal(e)
	}
	lab, e := di.manager.AcquireLab(context.Background(), p.DeviceSerial)
	if e != nil {
		t.Fatal(e)
	}
	defer lab.Close()
	if e = rt.restoreDevice(context.Background(), lab); e == nil {
		t.Fatal("foreign session was declared stopped")
	}
	saved, e := rt.loadJournal(p.DeviceSerial)
	if e != nil || saved == nil {
		t.Fatal("recovery journal discarded", e)
	}
	for _, call := range runner.calls {
		if strings.Contains(call, "--remove") {
			t.Fatal("mapping removed before owned session stopped")
		}
	}
}

// Concurrent capture, UI and TLS events must not persist an older snapshot
// after a newer in-memory update.
func TestDeviceConcurrentStateUpdatesKeepLatestPersistedSnapshot(t *testing.T) {
	d, _ := httpsRecoveryFixture(t)
	const count = 120
	start := make(chan struct{})
	var updates sync.WaitGroup
	for i := 0; i < count; i++ {
		updates.Add(1)
		go func() {
			defer updates.Done()
			<-start
			d.update(func(s *DeviceCaptureState) { s.UIObservations++ })
		}()
	}
	close(start)
	updates.Wait()
	got, err := d.rt.store.Task(d.t.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.DeviceCapture == nil || got.DeviceCapture.UIObservations != count || d.status().UIObservations != count {
		t.Fatalf("lost persisted device state: %+v; memory=%+v", got.DeviceCapture, d.status())
	}
}
