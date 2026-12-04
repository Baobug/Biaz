package research

// The MCP declaration and the durable workspace schema share one definition.
func CombinationHypothesisSchema() map[string]any {
	str := map[string]any{"type": "string", "minLength": 1}
	refs := map[string]any{"type": "array", "minItems": 1, "maxItems": 8, "items": str}
	step := map[string]any{"type": "object", "properties": map[string]any{"description": map[string]any{"type": "string", "minLength": 1, "maxLength": 2000}, "evidence_ids": refs}, "required": []string{"description", "evidence_ids"}, "additionalProperties": false}
	return map[string]any{"type": "object", "properties": map[string]any{"version": map[string]any{"type": "integer", "enum": []int{1}}, "source_id": str, "sample_id": str, "gate_rule": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"input": map[string]any{"type": "string", "enum": []string{"host", "host_path", "url"}}, "match": map[string]any{"type": "string", "enum": []string{"exact", "anchored_regex", "substring", "unanchored_regex"}}, "base_domains": map[string]any{"type": "array", "maxItems": 8, "items": str}}, "required": []string{"input", "match"}}, "entry": step, "gate": step, "bridge": step, "sink": step, "requires_login": map[string]any{"type": "boolean"}}, "required": []string{"version", "source_id", "sample_id", "entry", "gate", "bridge", "sink", "requires_login"}, "additionalProperties": false}
}
