// Package intelmeta describes observed App capabilities, not exploit verdicts.
package intelmeta

import (
	"fmt"
	"slices"
)

type AppSurface struct {
	Kind            string      `json:"kind"`
	State           string      `json:"state,omitempty"` // declared, observed, inferred, unknown
	Package         string      `json:"package,omitempty"`
	Version         string      `json:"version,omitempty"`
	Entry           string      `json:"entry,omitempty"`
	Handler         string      `json:"handler,omitempty"`
	Permission      string      `json:"permission,omitempty"`
	GrantState      string      `json:"grant_state,omitempty"` // never infer a grant from Manifest
	Bridge          string      `json:"bridge,omitempty"`
	Name            string      `json:"name,omitempty"`
	Signature       string      `json:"signature,omitempty"`
	Filter          *FilterRule `json:"filter,omitempty"`
	Inputs          []string    `json:"inputs,omitempty"`
	Outputs         []string    `json:"outputs,omitempty"`
	Prerequisites   []string    `json:"prerequisites,omitempty"`
	RelatedIntelIDs []string    `json:"related_intel_ids,omitempty"`
	EndpointIDs     []string    `json:"endpoint_ids,omitempty"`
	EvidenceIDs     []string    `json:"evidence_ids,omitempty"`
}
type FilterRule struct {
	Mode            string   `json:"mode,omitempty"` // allowlist, denylist, mixed, unknown
	Target          string   `json:"target,omitempty"`
	Pattern         string   `json:"pattern,omitempty"` // verbatim; Java/JS patterns are not Go regex
	Engine          string   `json:"engine,omitempty"`
	MatchMode       string   `json:"match_mode,omitempty"` // full, search, exact, prefix, suffix, glob, unknown
	Flags           string   `json:"flags,omitempty"`
	DecodeOrder     []string `json:"decode_order,omitempty"`
	EvaluationOrder string   `json:"evaluation_order,omitempty"`
	OnMatch         string   `json:"on_match,omitempty"`
	OnMiss          string   `json:"on_miss,omitempty"`
}

var SurfaceKinds = []string{"permission", "filter_rule", "jsapi", "deeplink", "component", "storage", "transport", "crypto", "other"}

func ValidateSurface(s *AppSurface) error {
	if s == nil {
		return nil
	}
	if !slices.Contains(SurfaceKinds, s.Kind) {
		return fmt.Errorf("app_surface.kind 无效")
	}
	if s.State != "" && !slices.Contains([]string{"declared", "observed", "inferred", "unknown"}, s.State) {
		return fmt.Errorf("app_surface.state 无效")
	}
	if s.GrantState != "" && !slices.Contains([]string{"declared", "granted", "denied", "unknown"}, s.GrantState) {
		return fmt.Errorf("app_surface.grant_state 无效")
	}
	if s.Filter != nil {
		if s.Filter.Mode != "" && !slices.Contains([]string{"allowlist", "denylist", "mixed", "unknown"}, s.Filter.Mode) {
			return fmt.Errorf("app_surface.filter.mode 无效")
		}
		if s.Filter.MatchMode != "" && !slices.Contains([]string{"full", "search", "exact", "prefix", "suffix", "glob", "unknown"}, s.Filter.MatchMode) {
			return fmt.Errorf("app_surface.filter.match_mode 无效")
		}
	}
	return nil
}
func SurfaceSchema() map[string]any {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	arr := func(desc string) map[string]any {
		return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
	}
	enum := func(values []string) map[string]any { return map[string]any{"type": "string", "enum": values} }
	props := map[string]any{
		"kind": enum(SurfaceKinds), "state": enum([]string{"declared", "observed", "inferred", "unknown"}), "package": str("App 包名"), "version": str("样本实际版本"), "entry": str("触达入口，含来源/上下文"), "handler": str("处理类、方法、文件与行号"), "permission": str("原始权限名"), "grant_state": enum([]string{"declared", "granted", "denied", "unknown"}), "bridge": str("JS 桥对象/注册名"), "name": str("JSAPI 方法、组件或能力名"), "signature": str("原始参数/类型、回调和返回值签名"), "inputs": arr("可接受的输入、来源和边界"), "outputs": arr("实际输出/能力/Sink，未证实用途留在 potential_use"), "prerequisites": arr("身份、版本、状态、来源门禁和权限前提"), "related_intel_ids": arr("可组合的已有情报 ID，不代表链已成立"), "endpoint_ids": arr("关联项目端点 ID"), "evidence_ids": arr("真实宿主证据 ID；静态片段可保留于 details.evidence")}
	props["filter"] = map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"mode": enum([]string{"allowlist", "denylist", "mixed", "unknown"}), "target": str("过滤 origin/host/url/path/package/参数中的哪一项"), "pattern": str("原始正则/规则，不改写、不试运行"), "engine": str("Java Pattern/JavaScript RegExp/字面比较及实际版本"), "match_mode": enum([]string{"full", "search", "exact", "prefix", "suffix", "glob", "unknown"}), "flags": str("大小写、多行等原始 flags"), "decode_order": arr("按实际执行顺序记录解码与规范化步骤"), "evaluation_order": str("黑白名单检查先后、短路逻辑与分支位置"), "on_match": str("匹配后的真实处理"), "on_miss": str("未匹配后的真实处理")}}
	return map[string]any{"type": "object", "properties": props, "required": []string{"kind"}, "additionalProperties": false}
}
