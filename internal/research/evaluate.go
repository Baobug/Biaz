package research

import (
	"encoding/json"
	"fmt"
	"sort"
)

type Entry struct {
	ID, Name, Source string
	Research         *Record
}
type FactState struct {
	Atom                Atom     `json:"atom"`
	Truth               Truth    `json:"truth"`
	Sources             []string `json:"source_ids"`
	Conflict            bool     `json:"conflict,omitempty"`
	Simulated           bool     `json:"simulated,omitempty"`
	seenTrue, seenFalse bool
}
type ConditionResult struct {
	Op      string            `json:"op"`
	Atom    *Atom             `json:"atom,omitempty"`
	Truth   Truth             `json:"truth"`
	Reason  string            `json:"reason,omitempty"`
	Sources []string          `json:"source_ids,omitempty"`
	Terms   []ConditionResult `json:"terms,omitempty"`
}
type Step struct {
	ID        string            `json:"intel_id"`
	Name      string            `json:"name"`
	Truth     Truth             `json:"truth"`
	Applied   bool              `json:"applied"`
	Reason    string            `json:"reason"`
	Condition ConditionResult   `json:"condition"`
	Checks    []ConditionResult `json:"checks,omitempty"`
	Add       []Atom            `json:"add,omitempty"`
	Remove    []Atom            `json:"remove,omitempty"`
	Consume   []Atom            `json:"consume,omitempty"`
}
type Result struct {
	Simulated   bool        `json:"simulated"`
	Deliverable bool        `json:"deliverable"`
	Steps       []Step      `json:"steps"`
	Facts       []FactState `json:"facts"`
}

func readAtom(atom Atom, input Binding, facts map[string]*FactState) ConditionResult {
	result := ConditionResult{Op: "atom", Atom: &atom, Truth: Unknown}
	if !knownBinding(input) || !knownBinding(atom.Binding) || !known(atom.Scope) {
		result.Reason = "主体、对象、版本、会话、状态或范围未明确"
		return result
	}
	if atom.Binding != input {
		result.Truth = False
		result.Reason = "能力与当前转换的输入绑定不一致"
		return result
	}
	if found := facts[atomKey(atom)]; found != nil {
		result.Truth = found.Truth
		result.Sources = append([]string(nil), found.Sources...)
		if found.Conflict {
			result.Reason = "同一绑定存在相反观察，保留 unknown"
		}
	} else {
		result.Reason = "没有该精确绑定的已知事实；缺失不等于 false"
	}
	return result
}
func evaluateCondition(c *Condition, input Binding, facts map[string]*FactState) ConditionResult {
	if c == nil {
		return ConditionResult{Op: "missing", Truth: Unknown, Reason: "前置条件尚未记录"}
	}
	if c.Op == "atom" {
		return readAtom(*c.Atom, input, facts)
	}
	result := ConditionResult{Op: c.Op, Terms: []ConditionResult{}}
	values := []Truth{}
	for i := range c.Terms {
		term := evaluateCondition(&c.Terms[i], input, facts)
		result.Terms = append(result.Terms, term)
		values = append(values, term.Truth)
	}
	if c.Op == "and" {
		result.Truth = And(values...)
	} else {
		result.Truth = Or(values...)
	}
	return result
}

// Evaluate applies an explicitly ordered plan to a private virtual state. It
// does not mutate the supplied entries, database, targets or original evidence.
func Evaluate(entries []Entry, order []string) (Result, error) {
	result := Result{Simulated: true, Deliverable: false, Steps: []Step{}, Facts: []FactState{}}
	if len(order) == 0 || len(order) > 32 {
		return result, fmt.Errorf("请选择 1–32 个有序能力转换")
	}
	facts := map[string]*FactState{}
	byID := map[string]Entry{}
	if len(entries) > 512 {
		return result, fmt.Errorf("单次推演最多读取 512 条研究记录")
	}
	for _, entry := range entries {
		if entry.Research != nil {
			raw, err := json.Marshal(entry.Research)
			if err != nil {
				return result, err
			}
			var normalized Record
			if err = json.Unmarshal(raw, &normalized); err != nil {
				return result, err
			}
			if err = Validate(&normalized); err != nil {
				return result, err
			}
			entry.Research = &normalized
		}
		byID[entry.ID] = entry
		r := entry.Research
		if r == nil || r.Kind != "weak_signal" {
			continue
		}
		for _, fact := range r.Facts {
			truth := fact.Truth
			if r.Truth != True || entry.Source == "" && len(r.EvidenceIDs) == 0 || !knownBinding(fact.Atom.Binding) || !known(fact.Atom.Scope) {
				truth = Unknown
			}
			key := atomKey(fact.Atom)
			state := facts[key]
			if state == nil {
				state = &FactState{Atom: fact.Atom, Truth: Unknown, Sources: []string{}}
				facts[key] = state
			}
			state.Sources = append(state.Sources, entry.ID)
			state.seenTrue = state.seenTrue || truth == True
			state.seenFalse = state.seenFalse || truth == False
			state.Conflict = state.seenTrue && state.seenFalse
			switch {
			case state.Conflict:
				state.Truth = Unknown
			case state.seenTrue:
				state.Truth = True
			case state.seenFalse:
				state.Truth = False
			default:
				state.Truth = Unknown
			}
		}
	}
	for _, id := range order {
		entry, ok := byID[id]
		if !ok || entry.Research == nil || entry.Research.Kind != "capability" {
			return result, fmt.Errorf("所选转换不存在或不属于当前研究上下文")
		}
		r := entry.Research
		step := Step{ID: id, Name: entry.Name, Truth: Unknown, Reason: "转换定义尚未完整记录", Condition: ConditionResult{Op: "missing", Truth: Unknown, Reason: "转换定义尚未记录"}}
		c := r.Conversion
		if c == nil {
			result.Steps = append(result.Steps, step)
			continue
		}
		output := c.Input
		if c.Output != nil {
			output = *c.Output
		}
		step.Condition = evaluateCondition(c.Requires, c.Input, facts)
		knownContext := True
		if !knownBinding(c.Input) || !knownBinding(output) || !known(c.EffectScope) || len(c.Add)+len(c.Remove)+len(c.Consume) == 0 {
			knownContext = Unknown
		}
		if entry.Source == "" && len(r.EvidenceIDs) == 0 {
			knownContext = Unknown
		}
		effectsValid := True
		for _, atom := range c.Add {
			if !knownBinding(atom.Binding) || !known(atom.Scope) {
				effectsValid = And(effectsValid, Unknown)
			} else if atom.Binding != output || atom.Scope != c.EffectScope {
				effectsValid = False
			}
		}
		for _, atom := range c.Remove {
			if !knownBinding(atom.Binding) || !known(atom.Scope) {
				effectsValid = And(effectsValid, Unknown)
			} else if atom.Binding != c.Input && atom.Binding != output {
				effectsValid = False
			}
		}
		consume := True
		consumeCheck := ConditionResult{Op: "consume", Truth: True, Reason: "无消耗资源", Terms: []ConditionResult{}}
		for _, atom := range c.Consume {
			check := readAtom(atom, c.Input, facts)
			consumeCheck.Terms = append(consumeCheck.Terms, check)
			consume = And(consume, check.Truth)
		}
		consumeCheck.Truth = consume
		if len(c.Consume) > 0 {
			consumeCheck.Reason = "每项消耗资源必须为 true，应用后在虚拟状态中变为 false"
		}
		step.Checks = []ConditionResult{{Op: "rule", Truth: r.Truth, Reason: "转换规则自身的来源支持状态"}, {Op: "context", Truth: knownContext, Reason: "输入/输出的主体、对象、版本、会话、状态、效果和来源必须明确"}, {Op: "scope", Truth: effectsValid, Reason: "新增效果必须匹配声明的输出绑定和效果范围"}, consumeCheck}
		step.Truth = And(r.Truth, knownContext, effectsValid, step.Condition.Truth, consume)
		switch step.Truth {
		case True:
			step.Applied = true
			step.Reason = "已在虚拟状态中应用；仍需独立动态验证与业务影响证据"
			step.Add, step.Remove, step.Consume = c.Add, c.Remove, c.Consume
			write := func(atoms []Atom, value Truth) {
				for _, atom := range atoms {
					facts[atomKey(atom)] = &FactState{Atom: atom, Truth: value, Sources: []string{id}, Simulated: true}
				}
			}
			write(c.Remove, False)
			write(c.Consume, False)
			write(c.Add, True)
		case False:
			step.Reason = "存在已否定条件、已消耗资源或绑定/范围不匹配，未应用效果"
		default:
			step.Reason = "存在 unknown 或证据缺口，未应用任何效果"
		}
		result.Steps = append(result.Steps, step)
	}
	keys := make([]string, 0, len(facts))
	for key := range facts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		result.Facts = append(result.Facts, *facts[key])
	}
	return result, nil
}
