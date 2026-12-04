package modelapi

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Responses tool outputs may contain image content. Chat tool messages cannot
// carry those image parts: preserve the tool result, then attach the images as
// a separate untrusted observation after the whole batch of tool results.
// In particular, never stringify base64 image data into billable text tokens.
func toolContent(output any) (string, []any, error) {
	if text, ok := output.(string); ok {
		return text, nil, nil
	}
	parts, ok := output.([]any)
	if !ok {
		raw, err := json.Marshal(output)
		return string(raw), nil, err
	}
	text := []string{}
	images := []any{}
	for _, raw := range parts {
		part := object(raw)
		switch str(part["type"]) {
		case "text", "input_text", "output_text":
			text = append(text, str(part["text"]))
		case "input_image":
			address := str(part["image_url"])
			if address == "" || len(address) > 4<<20 {
				return "", nil, fmt.Errorf("API 兼容层不支持该多模态工具输入")
			}
			images = append(images, map[string]any{"type": "image_url", "image_url": map[string]any{"url": address}})
		case "image":
			mime, data := str(part["mimeType"]), str(part["data"])
			if (mime != "image/jpeg" && mime != "image/png" && mime != "image/webp" && mime != "image/gif") || data == "" || len(data) > 3<<20 {
				return "", nil, fmt.Errorf("API 兼容层不支持该多模态工具输入")
			}
			images = append(images, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:" + mime + ";base64," + data}})
		case "input_file":
			return "", nil, fmt.Errorf("API 兼容层不支持该多模态工具文件输入")
		default:
			encoded, err := json.Marshal(raw)
			if err != nil {
				return "", nil, err
			}
			text = append(text, string(encoded))
		}
	}
	return strings.Join(text, "\n"), images, nil
}
