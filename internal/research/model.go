// Package research models observations and bounded, read-only capability
// transitions. It does not execute tools or confer vulnerability verdicts.
package research

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

type Truth string

const (
	True    Truth = "true"
	False   Truth = "false"
	Unknown Truth = "unknown"
)

func And(values ...Truth) Truth {
	if len(values) == 0 {
		return Unknown
	}
	result := True
	for _, v := range values {
		if v == False {
			return False
		}
		if v != True {
			result = Unknown
		}
	}
	return result
}
func Or(values ...Truth) Truth {
	if len(values) == 0 {
		return Unknown
	}
	result := False
	for _, v := range values {
		if v == True {
			return True
		}
		if v != False {
			result = Unknown
		}
	}
	return result
}

type Binding struct {
	Actor   string `json:"actor"`
	Object  string `json:"object"`
	Version string `json:"version"`
	Session string `json:"session"`
	State   string `json:"state"`
}
type Atom struct {
	Type string `json:"type"`
	Binding
	Scope string `json:"scope"`
}
type Fact struct {
	Atom  Atom  `json:"atom"`
	Truth Truth `json:"truth"`
}
type Condition struct {
	Op    string      `json:"op"`
	Atom  *Atom       `json:"atom,omitempty"`
	Terms []Condition `json:"terms,omitempty"`
}
type Conversion struct {
	Input       Binding    `json:"input"`
	Output      *Binding   `json:"output,omitempty"`
	EffectScope string     `json:"effect_scope"`
	Requires    *Condition `json:"requires,omitempty"`
	Add         []Atom     `json:"add,omitempty"`
	Remove      []Atom     `json:"remove,omitempty"`
	Consume     []Atom     `json:"consume,omitempty"`
}
type Record struct {
	Closure        string      `json:"closure,omitempty"`
	Kind           string      `json:"kind"`
	Truth          Truth       `json:"truth"`
	SourceSeverity string      `json:"source_severity,omitempty"`
	EvidenceIDs    []string    `json:"evidence_ids,omitempty"`
	Facts          []Fact      `json:"facts,omitempty"`
	Conversion     *Conversion `json:"conversion,omitempty"`
}

var atomType = regexp.MustCompile(`^[a-z][a-z0-9_.:-]{0,79}$`)

func normalizeTruth(value *Truth) error {
	if *value == "" {
		*value = Unknown
	}
	if *value != True && *value != False && *value != Unknown {
		return fmt.Errorf("事实值只能为 true / false / unknown")
	}
	return nil
}
func validateBinding(b *Binding) error {
	for _, p := range []*string{&b.Actor, &b.Object, &b.Version, &b.Session, &b.State} {
		*p = strings.TrimSpace(*p)
		if len(*p) > 1000 {
			return fmt.Errorf("能力主体、对象或上下文过长")
		}
	}
	return nil
}
func validateAtom(a *Atom) error {
	a.Type = strings.TrimSpace(a.Type)
	a.Scope = strings.TrimSpace(a.Scope)
	if !atomType.MatchString(a.Type) || len(a.Scope) > 1000 {
		return fmt.Errorf("能力类型需为小写标识符，作用范围最多 1000 字符")
	}
	return validateBinding(&a.Binding)
}
func validateCondition(c *Condition, depth int, nodes *int) error {
	*nodes++
	if depth > 8 || *nodes > 128 {
		return fmt.Errorf("条件最多 8 层、128 个节点")
	}
	switch c.Op {
	case "atom":
		if c.Atom == nil || len(c.Terms) > 0 {
			return fmt.Errorf("atom 条件需要唯一能力项")
		}
		return validateAtom(c.Atom)
	case "and", "or":
		if c.Atom != nil || len(c.Terms) == 0 || len(c.Terms) > 32 {
			return fmt.Errorf("AND/OR 组需要 1–32 个条件")
		}
		for i := range c.Terms {
			if e := validateCondition(&c.Terms[i], depth+1, nodes); e != nil {
				return e
			}
		}
	default:
		return fmt.Errorf("条件运算仅支持 atom / and / or")
	}
	return nil
}
func Validate(r *Record) error {
	if r == nil {
		return nil
	}
	if r.Closure != "" && !map[string]bool{"open": true, "needs_evidence": true, "closed": true, "excluded": true}[r.Closure] {
		return fmt.Errorf("closure 仅支持 open/needs_evidence/closed/excluded")
	}
	if r.Kind != "weak_signal" && r.Kind != "capability" {
		return fmt.Errorf("研究类型仅支持 weak_signal / capability")
	}
	if e := normalizeTruth(&r.Truth); e != nil {
		return e
	}
	r.SourceSeverity = strings.TrimSpace(r.SourceSeverity)
	if len(r.SourceSeverity) > 80 {
		return fmt.Errorf("来源严重度最多 80 字符")
	}
	if len(r.EvidenceIDs) > 32 || len(r.Facts) > 64 {
		return fmt.Errorf("每条研究记录最多 32 个证据引用、64 个事实")
	}
	for _, id := range r.EvidenceIDs {
		if strings.TrimSpace(id) == "" || len(id) > 256 {
			return fmt.Errorf("证据引用无效")
		}
	}
	if r.Kind == "weak_signal" && r.Conversion != nil {
		return fmt.Errorf("弱信号与能力转换请分别登记")
	}
	if r.Kind == "capability" && len(r.Facts) > 0 {
		return fmt.Errorf("转换声明不能自带已成立事实，请另存有来源的弱信号")
	}
	for i := range r.Facts {
		if e := validateAtom(&r.Facts[i].Atom); e != nil {
			return e
		}
		if e := normalizeTruth(&r.Facts[i].Truth); e != nil {
			return e
		}
	}
	if c := r.Conversion; c != nil {
		if e := validateBinding(&c.Input); e != nil {
			return e
		}
		if c.Output != nil {
			if e := validateBinding(c.Output); e != nil {
				return e
			}
		}
		c.EffectScope = strings.TrimSpace(c.EffectScope)
		if len(c.EffectScope) > 1000 {
			return fmt.Errorf("效果范围过长")
		}
		if c.Requires != nil {
			nodes := 0
			if e := validateCondition(c.Requires, 1, &nodes); e != nil {
				return e
			}
		}
		seen := map[string]bool{}
		for _, atoms := range [][]Atom{c.Add, c.Remove, c.Consume} {
			if len(atoms) > 32 {
				return fmt.Errorf("每种状态变更最多 32 项")
			}
			for i := range atoms {
				if e := validateAtom(&atoms[i]); e != nil {
					return e
				}
				key := atomKey(atoms[i])
				if seen[key] {
					return fmt.Errorf("add/remove/consume 不能重复或冲突")
				}
				seen[key] = true
			}
		}
	}
	encoded, _ := json.Marshal(r)
	if len(encoded) > 48<<10 {
		return fmt.Errorf("研究结构最大 48 KiB")
	}
	return nil
}
func known(value string) bool {
	s := strings.ToLower(strings.TrimSpace(value))
	return s != "" && s != "unknown" && s != "?" && s != "any" && s != "未知" && s != "待确认" && !strings.Contains(s, "*")
}
func knownBinding(b Binding) bool {
	return known(b.Actor) && known(b.Object) && known(b.Version) && known(b.Session) && known(b.State)
}
func atomKey(a Atom) string { encoded, _ := json.Marshal(a); return string(encoded) }
