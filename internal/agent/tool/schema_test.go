package tool

import (
	"encoding/json"
	"testing"
)

func TestNestedSchemasAndExternalRefs(t *testing.T) {
	schema := map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"oneOf": []any{map[string]any{"type": "string", "minLength": 3}, map[string]any{"type": "integer", "minimum": 1}}}}, "required": []string{"value"}, "additionalProperties": false}
	for _, raw := range []string{`{"value":"a"}`, `{"value":0}`, `{"value":true}`, `{"value":2,"extra":1}`} {
		if Validate(schema, json.RawMessage(raw)) == nil {
			t.Fatal(raw)
		}
	}
	if err := Validate(schema, json.RawMessage(`{"value":2}`)); err != nil {
		t.Fatal(err)
	}
	if Validate(map[string]any{"$ref": "http://127.0.0.1:1/private"}, json.RawMessage(`{}`)) == nil {
		t.Fatal("external schema loaded")
	}
}
