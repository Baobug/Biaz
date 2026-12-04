package platform

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
)

func TestReportDeviceCaptureCoverageUsesOnlyStoredDeviceObservations(t *testing.T) {
	s := testStore(t)
	task := Task{ID: "task-a", ProjectID: "project-a", DeviceTraffic: true}
	err := s.transaction(func(tx *sql.Tx) error {
		insert := func(id, project, taskID, source, kind, scheme, method, state string, status int) {
			t.Helper()
			raw, err := json.Marshal(map[string]string{"source": source, "payload_kind": kind, "scheme": scheme})
			if err != nil {
				t.Fatal(err)
			}
			_, err = tx.Exec(`INSERT INTO traffic(id,project_id,task_id,run_id,started_at,method,host,url,path,status,state,content_type,metadata,sealed) VALUES(?,?,?,'run','time',?,'test','/','/',?,?,'',?,X'00')`, id, project, taskID, method, status, state, raw)
			if err != nil {
				t.Fatal(err)
			}
		}
		device := func(id, kind, scheme, method, state string, status int) {
			insert(id, task.ProjectID, task.ID, "device", kind, scheme, method, state, status)
		}
		device("old-https", "", "https", "GET", "completed", 200)
		device("upgrade", "http_incomplete", "https", "GET", "running", 101)
		device("opaque", "tls_ciphertext", "https", "CONNECT", "opaque", 0)
		device("not-ready", "http_incomplete", "https", "GET", "interrupted", 0)
		insert("old-packet", task.ProjectID, task.ID, "device_packet", "", "", "PACKET", "blocked_udp", 0)
		insert("retry-packet", task.ProjectID, task.ID, "device_packet", "raw_packet", "", "PACKET", "blocked_udp", 0)
		insert("v6", task.ProjectID, task.ID, "device_packet", "raw_packet", "", "PACKET", "unsupported_ipv6", 0)
		insert("host", task.ProjectID, task.ID, "agent", "http_plaintext", "https", "GET", "completed", 200)
		insert("unknown-source", task.ProjectID, task.ID, "", "http_plaintext", "https", "GET", "completed", 200)
		insert("sibling", task.ProjectID, "other", "device", "http_plaintext", "https", "GET", "completed", 200)
		insert("another-project", "other", task.ID, "device", "http_plaintext", "https", "GET", "completed", 200)
		c, err := reportDeviceCaptureCoverage(tx, task)
		if err != nil {
			return err
		}
		if c == nil || c.HTTPSPlaintext != 1 || c.UpgradeHandshakes != 1 || c.OpaqueTLS != 1 || c.BlockedUDP != 2 || c.UnsupportedIPv6 != 1 {
			t.Fatalf("wrong counts: %+v", c)
		}
		if !strings.Contains(c.summary(), "数据包事件") {
			t.Fatal(c.summary())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if c, err := reportDeviceCaptureCoverage(nil, Task{ID: "host-only", ProjectID: "project-a", DeviceSerial: "project-default", Entry: "https://example.invalid/"}); err != nil || c != nil {
		t.Fatalf("unexpected query for host-only task: %+v, %v", c, err)
	}
}
