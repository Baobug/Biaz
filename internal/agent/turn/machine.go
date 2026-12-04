// Package turn defines pure phase transitions. Storage commits precede observation.
package turn

import "fmt"

var transitions = map[string][]string{
	"queued": {"preparing"}, "preparing": {"building_context"},
	"building_context": {"compacting", "requesting_model"}, "compacting": {"building_context"},
	"requesting_model": {"streaming", "retry_wait"}, "retry_wait": {"requesting_model"},
	"streaming": {"scheduling_tools", "completing", "building_context"}, "scheduling_tools": {"executing_tools", "waiting_permission"},
	"waiting_permission": {"executing_tools", "aggregating"}, "executing_tools": {"aggregating"},
	"aggregating": {"building_context"}, "completing": {"completed", "building_context"}, "stopping": {"paused", "cancelled", "interrupted"},
}

func Terminal(p string) bool {
	return p == "completed" || p == "failed" || p == "cancelled" || p == "interrupted" || p == "paused"
}
func Validate(from, to string) error {
	if !Terminal(from) && (to == "failed" || to == "stopping" || to == "interrupted") {
		return nil
	}
	for _, v := range transitions[from] {
		if v == to {
			return nil
		}
	}
	return fmt.Errorf("invalid turn transition %s → %s", from, to)
}
