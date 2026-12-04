package research

import (
	"encoding/json"
	"strings"
	"testing"
)

func binding() Binding {
	return Binding{Actor: "account-A", Object: "profile-A", Version: "2026.10", Session: "session-A", State: "active"}
}
func atom(kind string) Atom  { return Atom{Type: kind, Binding: binding(), Scope: "own-profile"} }
func leaf(a Atom) *Condition { return &Condition{Op: "atom", Atom: &a} }
func observation(id string, a Atom, value Truth) Entry {
	return Entry{ID: id, Source: "synthetic observation", Research: &Record{Kind: "weak_signal", Truth: True, Facts: []Fact{{Atom: a, Truth: value}}}}
}
func conversion(id string, condition *Condition, add Atom) Entry {
	return Entry{ID: id, Name: id, Source: "synthetic rule evidence", Research: &Record{Kind: "capability", Truth: True, Conversion: &Conversion{Input: binding(), EffectScope: "own-profile", Requires: condition, Add: []Atom{add}}}}
}

func TestThreeValuedLogic(t *testing.T) {
	for _, tt := range []struct{ a, b, and, or Truth }{{True, True, True, True}, {True, False, False, True}, {True, Unknown, Unknown, True}, {False, True, False, True}, {False, False, False, False}, {False, Unknown, False, Unknown}, {Unknown, True, Unknown, True}, {Unknown, False, False, Unknown}, {Unknown, Unknown, Unknown, Unknown}} {
		if And(tt.a, tt.b) != tt.and || Or(tt.a, tt.b) != tt.or {
			t.Fatal("incorrect truth table", tt)
		}
	}
	if And() != Unknown || Or() != Unknown {
		t.Fatal("empty conditions must not manufacture truth")
	}
}

func TestUnknownDoesNotCreateEffects(t *testing.T) {
	for _, variant := range []string{"missing_fact", "unknown_rule", "unknown_observation", "missing_context", "missing_source"} {
		t.Run(variant, func(t *testing.T) {
			input, output := atom("identity.authenticated"), atom("profile.read")
			rule := conversion("rule", leaf(input), output)
			fact := observation("fact", input, True)
			entries := []Entry{fact, rule}
			switch variant {
			case "missing_fact":
				entries = []Entry{rule}
			case "unknown_rule":
				rule.Research.Truth = Unknown
			case "unknown_observation":
				fact.Research.Truth = Unknown
			case "missing_context":
				rule.Research.Conversion.Input.Session = ""
			case "missing_source":
				fact.Source = ""
				entries[0].Source = ""
			}
			result, err := Evaluate(entries, []string{"rule"})
			if err != nil {
				t.Fatal(err)
			}
			if result.Steps[0].Applied || result.Steps[0].Truth == True || result.Deliverable || !result.Simulated {
				t.Fatal("unknown became truth", result)
			}
			for _, f := range result.Facts {
				if f.Atom.Type == output.Type {
					t.Fatal("blocked rule still produced effect")
				}
			}
		})
	}
}

func TestOrCanUseKnownBranchWithoutPromotingUnknown(t *testing.T) {
	known, missing := atom("identity.authenticated"), atom("alternate.available")
	rule := conversion("read", &Condition{Op: "or", Terms: []Condition{*leaf(missing), *leaf(known)}}, atom("profile.read"))
	result, err := Evaluate([]Entry{observation("observed", known, True), rule}, []string{"read"})
	if err != nil || !result.Steps[0].Applied || result.Steps[0].Condition.Terms[0].Truth != Unknown || result.Deliverable {
		t.Fatal("OR semantics incorrect", result, err)
	}
}

func TestConsumeRemoveAndExplicitOutputState(t *testing.T) {
	ready, once, obsolete := atom("identity.authenticated"), atom("resource.once"), atom("capability.obsolete")
	output := atom("profile.read")
	output.State = "prepared"
	rule := conversion("prepare", leaf(ready), output)
	next := binding()
	next.State = "prepared"
	rule.Research.Conversion.Output = &next
	rule.Research.Conversion.Consume = []Atom{once}
	rule.Research.Conversion.Remove = []Atom{obsolete}
	second := conversion("use", leaf(output), Atom{Type: "profile.export_own", Binding: next, Scope: "own-profile"})
	second.Research.Conversion.Input = next
	entries := []Entry{observation("a", ready, True), observation("b", once, True), observation("c", obsolete, True), rule, second}
	before, _ := json.Marshal(entries)
	result, err := Evaluate(entries, []string{"prepare", "prepare", "use"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Steps[0].Applied || result.Steps[1].Applied || result.Steps[1].Truth != False || !result.Steps[2].Applied {
		t.Fatal("single-use/state transition incorrect", result.Steps)
	}
	for _, state := range result.Facts {
		if (state.Atom.Type == once.Type || state.Atom.Type == obsolete.Type) && state.Truth != False {
			t.Fatal("resource not consumed/removed")
		}
	}
	after, _ := json.Marshal(entries)
	if string(before) != string(after) {
		t.Fatal("evaluation mutated persisted input")
	}
}

func TestBindingsScopesAndConflictsAreNotSilentlyJoined(t *testing.T) {
	input := atom("identity.authenticated")
	for _, field := range []string{"actor", "object", "version", "session", "state", "scope"} {
		fact := input
		switch field {
		case "actor":
			fact.Actor = "B"
		case "object":
			fact.Object = "other"
		case "version":
			fact.Version = "older"
		case "session":
			fact.Session = "expired"
		case "state":
			fact.State = "inactive"
		case "scope":
			fact.Scope = "other-scope"
		}
		result, err := Evaluate([]Entry{observation("fact", fact, True), conversion("rule", leaf(input), atom("profile.read"))}, []string{"rule"})
		if err != nil || result.Steps[0].Applied {
			t.Fatal("cross-binding join", field, err)
		}
	}
	entries := []Entry{observation("yes", input, True), observation("no", input, False), observation("yes-again", input, True), conversion("rule", leaf(input), atom("profile.read"))}
	result, err := Evaluate(entries, []string{"rule"})
	if err != nil || result.Steps[0].Truth != Unknown || !result.Facts[0].Conflict {
		t.Fatal("conflict was resolved by voting", result, err)
	}
	rule := conversion("scope", leaf(input), atom("profile.read"))
	rule.Research.Conversion.Add[0].Scope = "all-profiles"
	result, err = Evaluate([]Entry{observation("yes", input, True), rule}, []string{"scope"})
	if err != nil || result.Steps[0].Truth != False {
		t.Fatal("undeclared output scope applied", result, err)
	}
}

func TestInvalidOrSelfConfirmingModelsAreRejected(t *testing.T) {
	rule := conversion("rule", leaf(atom("ready")), atom("effect"))
	rule.Research.Facts = []Fact{{Atom: atom("ready"), Truth: True}}
	if _, err := Evaluate([]Entry{rule}, []string{"rule"}); err == nil {
		t.Fatal("rule created its own premise")
	}
	rule.Research.Facts = nil
	rule.Research.Conversion.Consume = rule.Research.Conversion.Add
	if _, err := Evaluate([]Entry{rule}, []string{"rule"}); err == nil {
		t.Fatal("conflicting deltas accepted")
	}
	rule.Research.Conversion.Consume = nil
	rule.Research.Conversion.Requires = &Condition{Op: "and"}
	if _, err := Evaluate([]Entry{rule}, []string{"rule"}); err == nil {
		t.Fatal("empty AND manufactured truth")
	}
	if _, err := Evaluate(nil, []string{"foreign"}); err == nil || strings.Contains(err.Error(), "foreign") {
		t.Fatal("foreign rule accepted or disclosed")
	}
}
