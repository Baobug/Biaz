package intelmcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"
)

// Bound bulky read results before they enter the model's durable history. The
// complete response stays in a private task file. Explicit secret retrieval
// and mutation acknowledgements are not silently transformed or spilled.
func budgetToolText(name, text string) (string, error) {
	switch name {
	case "blackboard_read", "probe_server_status", "intel_list", "knowledge_list", "knowledge_guide", "skill_load", "validation_status", "work_evidence", "android_deeplinks", "device_ui_observe", "device_ui_action":
	default:
		return text, nil
	}
	if len(text) <= 8192 {
		return text, nil
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return "", fmt.Errorf("工具响应无法索引")
	}
	if name == "intel_list" {
		return budgetIntelList(value)
	}
	// Image blocks are handled separately by uiContent, never saved as base64
	// text or counted as the structured text budget.
	if _, ok := value["image"]; ok {
		return text, nil
	}
	dir := "artifacts/tool-results"
	// os.Root refuses workspace escapes even if an agent plants a symlink.
	r, err := os.OpenRoot(".")
	if err != nil {
		return "", err
	}
	defer r.Close()
	if err = r.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(text))
	path := filepath.ToSlash(filepath.Join(dir, hex.EncodeToString(h[:])+".json"))
	f, err := r.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		_, err = f.WriteString(text)
		ce := f.Close()
		if err == nil {
			err = ce
		}
	} else if os.IsExist(err) {
		info, e := r.Lstat(path)
		if e != nil || !info.Mode().IsRegular() {
			return "", fmt.Errorf("结果索引文件无效")
		}
		in, e := r.Open(path)
		if e != nil {
			return "", e
		}
		hash := sha256.New()
		n, e := io.Copy(hash, io.LimitReader(in, int64(len(text))+1))
		in.Close()
		if e != nil || n != int64(len(text)) || hex.EncodeToString(hash.Sum(nil)) != hex.EncodeToString(h[:]) {
			return "", fmt.Errorf("结果索引被修改")
		}
		err = nil
	}
	if err != nil {
		return "", fmt.Errorf("完整工具结果保存失败")
	}
	result := map[string]any{"partial": true, "full_result_path": path, "sha256": hex.EncodeToString(h[:]), "bytes": len(text), "note": "以下为预览；完整响应按路径分段读取。数组可能未全部返回，分页元数据保留；未见不代表不存在。"}
	keys := make([]string, 0, len(value))
	for k := range value {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	// Preserve paging/state and identity fields before optional large previews.
	for _, k := range []string{"id", "status", "snapshot_id", "request_id", "next_offset", "total", "offset", "limit", "finding_id", "attempt_id"} {
		if v, ok := value[k]; ok {
			result[k] = v
		}
	}
	for _, k := range keys {
		if k == "image" {
			continue
		}
		candidate := compactToolValue(value[k], 0)
		result[k] = candidate
		raw, _ := json.Marshal(result)
		if len(raw) > 7800 {
			delete(result, k)
		}
	}
	raw, err := json.Marshal(result)
	return string(raw), err
}

// Intelligence already has an encrypted durable store. Large list responses
// expose bounded metadata and IDs; never spill decrypted credentials to disk.
func budgetIntelList(value map[string]any) (string, error) {
	items, _ := value["items"].([]any)
	out := []any{}
	result := map[string]any{"partial": true, "items": out, "notice": "列表仅为元数据预览；完整原文通过 intel_get(id) 获取，不自动落盘解密凭据。"}
	for _, k := range []string{"total", "offset", "scope", "remaining", "read_only"} {
		if v, ok := value[k]; ok {
			result[k] = v
		}
	}
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		preview := map[string]any{}
		for _, k := range []string{"id", "type", "name", "version", "asset", "task_id", "source_task_id", "scope_status"} {
			if v, ok := m[k]; ok {
				preview[k] = compactToolValue(v, 0)
			}
		}
		out = append(out, preview)
		result["items"] = out
		raw, _ := json.Marshal(result)
		if len(raw) > 7400 {
			out = out[:len(out)-1]
			break
		}
	}
	result["items"], result["limit"] = out, len(out)
	if offset, ok := value["offset"].(float64); ok {
		next := int(offset) + len(out)
		if total, ok := value["total"].(float64); ok && next < int(total) {
			result["next_offset"] = next
		} else {
			result["next_offset"] = nil
		}
	}
	raw, err := json.Marshal(result)
	return string(raw), err
}
func compactToolValue(value any, depth int) any {
	if depth > 4 {
		return "[详见完整文件]"
	}
	switch v := value.(type) {
	case string:
		if len(v) > 768 {
			b := []byte(v)[:768]
			for !utf8.Valid(b) {
				b = b[:len(b)-1]
			}
			return string(b) + "… [详见完整文件]"
		}
		return v
	case []any:
		out := []any{}
		for _, item := range v[:min(len(v), 6)] {
			out = append(out, compactToolValue(item, depth+1))
		}
		return out
	case map[string]any:
		out := map[string]any{}
		keys := []string{}
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys[:min(len(keys), 16)] {
			out[k] = compactToolValue(v[k], depth+1)
		}
		return out
	default:
		return v
	}
}
