package provider

import (
	"baiz/internal/agent/contract"
	"baiz/internal/modelapi"
	"context"
	"encoding/json"
	"fmt"
)

type Client struct{ client *modelapi.Client }

func New(config modelapi.Config) *Client { return &Client{modelapi.New(config)} }
func (p *Client) Stream(ctx context.Context, req contract.Request, delta func(string) error) (contract.Response, error) {
	input := []any{}
	for _, m := range req.Messages {
		for _, raw := range m.Native {
			var item map[string]any
			if err := json.Unmarshal(raw, &item); err != nil {
				return contract.Response{}, err
			}
			input = append(input, item)
		}
		if m.Role == "tool" {
			var content any = m.Text
			if m.Content != nil {
				content = m.Content
			}
			input = append(input, map[string]any{"type": "function_call_output", "call_id": m.CallID, "output": content})
			continue
		}
		if m.Text != "" {
			input = append(input, map[string]any{"role": m.Role, "content": m.Text})
		}
		for _, call := range m.Calls {
			input = append(input, map[string]any{"type": "function_call", "call_id": call.ID, "name": call.Name, "arguments": string(call.Arguments)})
		}
	}
	definitions := []any{}
	for _, t := range req.Tools {
		definitions = append(definitions, map[string]any{"type": "function", "name": t.Name, "description": t.Description, "parameters": t.Schema})
	}
	request := map[string]any{"instructions": req.System, "input": input, "tools": definitions, "store": false, "include": []any{"reasoning.encrypted_content"}}
	// MaxOutput 0 means the provider decides; sending an explicit cap would
	// silently replace its default with Baiz's fallback.
	if req.MaxOutput > 0 {
		request["max_output_tokens"] = req.MaxOutput
	}
	raw, info, err := p.client.StreamWithDiagnostics(ctx, request, delta)
	if err != nil {
		return contract.Response{}, err
	}
	out := contract.Response{Text: modelapi.Text(raw), Incomplete: raw["status"] == "incomplete"}
	if raw["status"] == "failed" {
		return out, fmt.Errorf("provider response failed")
	}
	if items, ok := raw["output"].([]any); ok {
		for _, item := range items {
			if v, ok := item.(map[string]any); ok && (v["type"] == "reasoning" || v["type"] == "provider_reasoning") {
				encoded, _ := json.Marshal(v)
				out.Native = append(out.Native, encoded)
			}
		}
	}
	data, _ := json.Marshal(raw)
	var parsed struct {
		Usage struct {
			Input        int64 `json:"input_tokens"`
			Output       int64 `json:"output_tokens"`
			Total        int64 `json:"total_tokens"`
			InputDetails struct {
				Cached int64 `json:"cached_tokens"`
			} `json:"input_tokens_details"`
			OutputDetails struct {
				Reasoning int64 `json:"reasoning_tokens"`
			} `json:"output_tokens_details"`
		} `json:"usage"`
		Output []struct {
			Type, Name, Arguments string
			CallID                string `json:"call_id"`
		} `json:"output"`
	}
	if err = json.Unmarshal(data, &parsed); err != nil {
		return out, err
	}
	u := parsed.Usage
	out.Usage = contract.Usage{Input: u.Input, Output: u.Output, Total: u.Total, Cached: u.InputDetails.Cached, Reasoning: u.OutputDetails.Reasoning}
	if out.Usage.Total == 0 {
		out.Usage.Total = u.Input + u.Output
	}
	seen := map[string]int{}
	var batch []contract.Call
	for _, v := range parsed.Output {
		if v.Type == "function_call" {
			ordinal := len(batch) + 1
			if v.CallID == "" {
				return out, modelapi.ToolCallError("missing_call_id", ordinal, 0, 0)
			}
			if previous := seen[v.CallID]; previous != 0 {
				return out, modelapi.ToolCallError("duplicate_call_id", ordinal, previous, 0)
			}
			if err := info.ValidateArguments(ordinal, v.Arguments); err != nil {
				return out, err
			}
			seen[v.CallID] = ordinal
			batch = append(batch, contract.Call{ID: v.CallID, Name: v.Name, Arguments: json.RawMessage(v.Arguments)})
		}
	}
	out.Calls = batch
	return out, nil
}
