package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"
)

func TestStdioLifecycleAndCancellation(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := Attach(a, a, func() { a.Close(); b.Close() })
	defer c.Close()
	go func() {
		scan := bufio.NewScanner(b)
		encoder := json.NewEncoder(b)
		for scan.Scan() {
			var v map[string]any
			json.Unmarshal(scan.Bytes(), &v)
			if v["method"] == "initialize" {
				encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": v["id"], "result": map[string]any{"capabilities": map[string]any{}}})
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.Init(ctx); err != nil {
		t.Fatal(err)
	}
	callctx, stop := context.WithCancel(ctx)
	go func() { time.Sleep(10 * time.Millisecond); stop() }()
	if _, err := c.Call(callctx, "tools/call", map[string]any{}); err == nil {
		t.Fatal("cancelled MCP succeeded")
	}
}
