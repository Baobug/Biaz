package device

import (
	"context"
	"testing"
)

func (r *memoryRegistry) Delete(ctx context.Context, serial string) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.devices, serial)
	return nil
}
func TestUnregisterHonorsDeviceLeaseAndNeverRunsADB(t *testing.T) {
	reg := &memoryRegistry{devices: map[string]Device{"offline-test": {Serial: "offline-test", Registered: true}}}
	manager := NewManager(reg, Options{Resolver: func(tool, configured string) (string, error) {
		t.Fatal("registry deletion invoked a device tool", tool)
		return "", nil
	}})
	defer manager.Close()
	release, e := acquire(context.Background(), &manager.deviceLocks, "offline-test")
	if e != nil {
		t.Fatal(e)
	}
	if e = manager.Unregister(context.Background(), "offline-test"); e == nil {
		t.Fatal("deleted a device held by a lab")
	}
	release()
	if e = manager.Unregister(context.Background(), "offline-test"); e != nil {
		t.Fatal(e)
	}
	if len(reg.devices) != 0 {
		t.Fatal("device remains registered")
	}
	if lab, e := manager.AcquireLab(context.Background(), "offline-test"); e == nil {
		lab.Close()
		t.Fatal("deleted device acquired a lab")
	}
}

type detachedMemoryRegistry struct{ *memoryRegistry }

func (r detachedMemoryRegistry) Detach(ctx context.Context, serial string) error {
	return r.Delete(ctx, serial)
}
func TestTransactionalDetachPreservesLeaseWhileRemovingRegistration(t *testing.T) {
	reg := detachedMemoryRegistry{&memoryRegistry{devices: map[string]Device{"offline-test": {Serial: "offline-test", Registered: true}}}}
	manager := NewManager(reg, Options{Resolver: func(tool, configured string) (string, error) {
		t.Fatal("metadata detach invoked device tools")
		return "", nil
	}})
	defer manager.Close()
	release, e := acquire(context.Background(), &manager.deviceLocks, "offline-test")
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	if e = manager.Unregister(context.Background(), "offline-test"); e != nil {
		t.Fatal(e)
	}
	if len(reg.devices) != 0 {
		t.Fatal("device still registered")
	}
	gate, _ := manager.deviceLocks.Load("offline-test")
	if len(gate.(chan struct{})) != 1 {
		t.Fatal("detach released an executing worker's lease")
	}
}
