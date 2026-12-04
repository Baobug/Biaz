package turn

import "testing"

func TestNoCompletionBeforeToolSettlement(t *testing.T) {
	for _, p := range []string{"queued", "preparing", "executing_tools", "waiting_permission"} {
		if Validate(p, "completed") == nil {
			t.Fatalf("premature completion from %s", p)
		}
	}
	for _, p := range []string{"completed", "failed", "cancelled", "paused"} {
		if Validate(p, "streaming") == nil {
			t.Fatalf("terminal resurrection from %s", p)
		}
	}
	if err := Validate("aggregating", "building_context"); err != nil {
		t.Fatal(err)
	}
}
