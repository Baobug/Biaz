package platform

import (
	"baiz/internal/research"
	"encoding/json"
	"fmt"
	"strings"
)

type agentFinding struct {
	Hypothesis        *CombinationHypothesis `json:"hypothesis,omitempty"`
	Analysis          *FindingAnalysis       `json:"analysis,omitempty"`
	Details           *IntelDetails          `json:"details,omitempty"`
	Title             string                 `json:"title"`
	Severity          string                 `json:"severity"`
	Description       string                 `json:"description"`
	Kind              string                 `json:"kind,omitempty"`
	Research          *research.Record       `json:"research,omitempty"`
	DynamicValidation *DynamicValidation     `json:"dynamic_validation,omitempty"`
}

// Classification, never scanner severity, decides whether a result is research
// intelligence or a business finding. Explicit research cannot become a finding.
func normalizeResearchResult(result *agentResult, runID string) error {
	if len(result.WeakSignals) > 100 || len(result.IntelUpdates) > 100 || len(result.Findings) > 100 {
		return fmt.Errorf("单次结果条目过多")
	}
	for _, signal := range result.WeakSignals {
		if signal.Research == nil {
			signal.Research = &research.Record{Kind: "weak_signal", Truth: research.Unknown}
		}
		if signal.Research.Kind != "weak_signal" {
			return fmt.Errorf("weak_signals 只接受弱信号观察")
		}
		// A weak signal with no name, no value and no details carries zero
		// observations. Persisting it creates a self-descriptive placeholder
		// that becomes a validation candidate no hypothesis can ever cite.
		if intelInputEmpty(signal) {
			continue
		}
		if signal.Type == "" {
			signal.Type = "note"
		}
		if signal.Source == "" {
			signal.Source = "BaizAgent 研究观察 · " + runID
		}
		result.IntelUpdates = append(result.IntelUpdates, signal)
	}
	findings := []agentFinding{}
	for _, finding := range result.Findings {
		if !validFindingAnalysis(finding.Analysis) {
			return fmt.Errorf("报告成因/危害/修复分析每项最多8000字节")
		}
		if finding.Kind != "" && finding.Kind != "business_vulnerability" && finding.Kind != "weak_signal" && finding.Kind != "capability" {
			return fmt.Errorf("发现分类无效，请区分业务候选与研究情报")
		}
		if finding.Research == nil && finding.Kind != "weak_signal" && finding.Kind != "capability" {
			findings = append(findings, finding)
			continue
		}
		metadata := finding.Research
		if metadata == nil {
			metadata = &research.Record{Kind: finding.Kind, Truth: research.Unknown}
		}
		if metadata.SourceSeverity == "" {
			metadata.SourceSeverity = finding.Severity
		}
		value := finding.Description
		if strings.TrimSpace(value) == "" {
			value = finding.Title
		}
		result.IntelUpdates = append(result.IntelUpdates, IntelInput{Details: finding.Details, Type: "note", Name: truncateText(finding.Title, 240), Value: value, Source: "BaizAgent 研究观察 · " + runID, Research: metadata})
	}
	kept := result.IntelUpdates[:0]
	for i := range result.IntelUpdates {
		update := &result.IntelUpdates[i]
		if update.Research == nil {
			kept = append(kept, *update)
			continue
		}
		if intelInputEmpty(*update) {
			// Metadata-only observation: no fact to record, and persisting it
			// would only spawn an unverifiable placeholder candidate.
			continue
		}
		if update.Type == "" {
			update.Type = "note"
		}
		if update.Source == "" {
			update.Source = "BaizAgent 研究观察 · " + runID
		}
		if strings.TrimSpace(update.Value) == "" {
			if update.Name != "" {
				update.Value = update.Name
			} else {
				encoded, _ := json.Marshal(update.Research)
				update.Value = string(encoded)
			}
		}
		kept = append(kept, *update)
	}
	result.IntelUpdates = kept
	result.Findings = findings
	result.WeakSignals = nil
	return nil
}

func intelInputEmpty(in IntelInput) bool {
	for _, v := range []string{in.Name, in.Value, in.Notes, in.Asset, in.Method, in.Version} {
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return intelDetailsEmpty(in.Details)
}

func intelDetailsEmpty(d *IntelDetails) bool {
	if d != nil && d.AppSurface != nil {
		return false
	}
	if d == nil {
		return true
	}
	for _, v := range []string{d.DiscoveryLocation, d.DiscoveryMethod, d.ObservedAt, d.Evidence, d.Purpose, d.ValueLevel, d.ValueReason, d.Prerequisites, d.PotentialUse, d.Limitations, d.NextValidation} {
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return true
}

// Legacy ingestion filled an empty observation's value with its own research
// metadata JSON ({"kind":"weak_signal","truth":"unknown"}). Such a
// self-description is still empty substance.
func placeholderIntelValue(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" {
		return true
	}
	var m map[string]any
	if json.Unmarshal([]byte(v), &m) != nil || m == nil {
		return false
	}
	for k := range m {
		switch k {
		case "kind", "truth", "closure", "source_severity", "evidence_ids":
		default:
			return false
		}
	}
	_, hasKind := m["kind"]
	return hasKind
}

func placeholderIntelFields(name, value string, details *IntelDetails) bool {
	return strings.TrimSpace(name) == "" && placeholderIntelValue(value) && intelDetailsEmpty(details)
}

// Original execution evidence stays available in history. Delivery reports
// include the business view rather than embedding raw intelligence arrays.
func deliveryEvidence(evidence Evidence) string {
	if evidence.Kind != "native" {
		return evidence.Content
	}
	var result agentResult
	raw := strings.TrimSpace(evidence.Content)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	if json.Unmarshal([]byte(raw), &result) != nil {
		return "原始执行记录保留在执行历史，未分类材料不进入业务报告正文。"
	}
	if normalizeResearchResult(&result, "") != nil {
		return "原始执行记录保留在执行历史，分类尚未完成。"
	}
	result.IntelUpdates = nil
	result.WeakSignals = nil
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "执行记录保留在执行历史。"
	}
	return string(encoded)
}
