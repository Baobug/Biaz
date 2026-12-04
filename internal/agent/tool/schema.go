package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/santhosh-tekuri/jsonschema/v5"
)

// Schema references may only resolve within this tool schema, never via network or local files.
func Validate(schema map[string]any, raw json.RawMessage) error {
	if len(raw) > 1<<20 {
		return fmt.Errorf("tool arguments exceed 1 MiB")
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	data, err := json.Marshal(schema)
	if err != nil {
		return err
	}
	c := jsonschema.NewCompiler()
	c.LoadURL = func(string) (io.ReadCloser, error) { return nil, fmt.Errorf("external schema references are disabled") }
	const uri = "https://baiz.invalid/tool.json"
	if err = c.AddResource(uri, bytes.NewReader(data)); err != nil {
		return err
	}
	compiled, err := c.Compile(uri)
	if err != nil {
		return err
	}
	return compiled.Validate(value)
}
func Object(properties map[string]any, required ...string) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}
func String() map[string]any { return map[string]any{"type": "string"} }
