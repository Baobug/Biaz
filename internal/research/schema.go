package research

func textSchema() map[string]any { return map[string]any{"type": "string", "maxLength": 1000} }
func truthSchema() map[string]any {
	return map[string]any{"type": "string", "enum": []string{"true", "false", "unknown"}, "description": "缺省 unknown；未知绝不能作为真前提"}
}
func bindingProperties() map[string]any {
	return map[string]any{"actor": textSchema(), "object": textSchema(), "version": textSchema(), "session": textSchema(), "state": textSchema()}
}
func Definitions() map[string]any {
	atom := bindingProperties()
	atom["type"] = map[string]any{"type": "string", "pattern": `^[a-z][a-z0-9_.:-]{0,79}$`}
	atom["scope"] = textSchema()
	return map[string]any{
		"research_binding":   map[string]any{"type": "object", "properties": bindingProperties(), "additionalProperties": false},
		"research_atom":      map[string]any{"type": "object", "properties": atom, "required": []string{"type"}, "additionalProperties": false},
		"research_condition": map[string]any{"type": "object", "properties": map[string]any{"op": map[string]any{"type": "string", "enum": []string{"atom", "and", "or"}}, "atom": map[string]any{"$ref": "#/$defs/research_atom"}, "terms": map[string]any{"type": "array", "minItems": 1, "maxItems": 32, "items": map[string]any{"$ref": "#/$defs/research_condition"}}}, "required": []string{"op"}, "additionalProperties": false},
	}
}
func Schema() map[string]any {
	atoms := func() map[string]any {
		return map[string]any{"type": "array", "maxItems": 32, "items": map[string]any{"$ref": "#/$defs/research_atom"}}
	}
	return map[string]any{"type": "object", "properties": map[string]any{
		"kind":  map[string]any{"type": "string", "enum": []string{"weak_signal", "capability"}, "description": "研究情报，不能作为业务漏洞交付"},
		"truth": truthSchema(), "closure": map[string]any{"type": "string", "enum": []string{"open", "needs_evidence", "closed", "excluded"}}, "source_severity": map[string]any{"type": "string", "maxLength": 80, "description": "保留扫描器原始严重度，不作为丢弃依据"},
		"evidence_ids": map[string]any{"type": "array", "maxItems": 32, "items": map[string]any{"type": "string"}},
		"facts":        map[string]any{"type": "array", "maxItems": 64, "description": "仅弱信号可记录观察事实，转换声明不能自行创建前提", "items": map[string]any{"type": "object", "properties": map[string]any{"atom": map[string]any{"$ref": "#/$defs/research_atom"}, "truth": truthSchema()}, "required": []string{"atom"}, "additionalProperties": false}},
		"conversion":   map[string]any{"type": "object", "properties": map[string]any{"input": map[string]any{"$ref": "#/$defs/research_binding"}, "output": map[string]any{"$ref": "#/$defs/research_binding"}, "effect_scope": textSchema(), "requires": map[string]any{"$ref": "#/$defs/research_condition"}, "add": atoms(), "remove": atoms(), "consume": atoms()}, "additionalProperties": false},
	}, "required": []string{"kind"}, "additionalProperties": false}
}
