package platform

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// Repair only an orphan comma-and-quote after a fully decoded string at the
// known dynamic_validation.detail path. No field/value is inferred or changed;
// every byte outside this delimiter is retained and the whole JSON must parse.
func repairResultPunctuation(output string) (string, bool) {
	raw := strings.TrimSpace(output)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	if json.Valid([]byte(raw)) {
		return output, false
	}
	d := json.NewDecoder(strings.NewReader(raw))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return output, false
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return output, false
		}
		if key != "dynamic_validation" {
			var value json.RawMessage
			if d.Decode(&value) != nil {
				return output, false
			}
			continue
		}
		token, err = d.Token()
		if err != nil || token != json.Delim('{') {
			return output, false
		}
		for d.More() {
			field, e := d.Token()
			if e != nil {
				return output, false
			}
			var value json.RawMessage
			if d.Decode(&value) != nil {
				return output, false
			}
			if field != "detail" {
				continue
			}
			var text string
			if json.Unmarshal(value, &text) != nil {
				return output, false
			}
			i := int(d.InputOffset())
			for i < len(raw) && bytes.ContainsRune([]byte(" \t\n\r"), rune(raw[i])) {
				i++
			}
			if i >= len(raw) || raw[i] != ',' {
				return output, false
			}
			k := i + 1
			for k < len(raw) && bytes.ContainsRune([]byte(" \t\n\r"), rune(raw[k])) {
				k++
			}
			if k+1 >= len(raw) || raw[k] != '"' || raw[k+1] != '}' {
				return output, false
			}
			fixed := raw[:i] + raw[k+1:]
			if json.Valid([]byte(fixed)) {
				return fixed, true
			}
			return output, false
		}
		return output, false
	}
	return output, false
}

func (rt *RuntimeIntegration) recordResultPunctuation(task Task, run RuntimeRun, path, fixed string) error {
	digest := sha256.Sum256([]byte(fixed))
	raw, _ := json.Marshal(map[string]any{"original_path": path, "fixed_sha256": hex.EncodeToString(digest[:]), "change": "移除dynamic_validation.detail后的孤立逗号和引号；字段值不变"})
	return rt.store.transaction(func(tx *sql.Tx) error {
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		current.Evidence = append(current.Evidence, Evidence{ID: id("evidence"), Module: run.Module, Kind: "json_format_repair", Title: "宿主JSON分隔符修复（非验证证据）", Content: string(raw), CreatedAt: now()})
		event(&current, "result_format_repaired", "宿主修复最终JSON的孤立分隔符；原文已保留，字段值与验证结论不变。")
		return save(tx, "task", current.ID, current)
	})
}
