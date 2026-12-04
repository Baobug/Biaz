package main

import (
	"baiz/internal/host"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExistingWorkbenchRequiresMatchingApplicationAndData(t *testing.T) {
	root := t.TempDir()
	application, id := "baiz", host.DataIdentity(root)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"status": "ok", "application": application, "data_id": id})
	}))
	defer server.Close()
	addr := strings.TrimPrefix(server.URL, "http://")
	if !existingWorkbench(addr, root) {
		t.Fatal("running Baiz instance not recognized")
	}
	application = "other"
	if existingWorkbench(addr, root) {
		t.Fatal("unrelated service recognized as Baiz")
	}
	application = "baiz"
	id = "other-data"
	if existingWorkbench(addr, root) {
		t.Fatal("different data directory reused")
	}
	for _, addr := range []string{"evil.example:39190", "192.0.2.1:80"} {
		if _, e := workbenchURL(addr); e == nil {
			t.Fatal("non-local browser target accepted")
		}
	}
}
