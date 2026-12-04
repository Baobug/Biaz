package agentcontext

import (
	"baiz/internal/agent/contract"
	"strings"
	"testing"
)

func TestImageTransportBytesAreNotCountedAsTextAndRemainOriginal(t *testing.T) {
	url := "data:image/png;base64," + strings.Repeat("A", 1<<20)
	part := map[string]any{"type": "input_image", "image_url": url}
	messages := []contract.Message{{Role: "tool", Text: "screen", Content: []any{part}}}
	if count := Estimate(messages); count > 10000 || count < 8192 {
		t.Fatal("invalid multimodal estimate", count)
	}
	if part["image_url"] != url {
		t.Fatal("estimation changed actual image data")
	}
}
