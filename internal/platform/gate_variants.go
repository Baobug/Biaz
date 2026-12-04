package platform

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

// Matrix requirements come from explicit rule structure, never class names or
// prose keywords. Missing fields in historical hypotheses stay compatible.
func gateCandidateNeedsVariantMatrix(c ValidationCandidate) bool {
	return c.Hypothesis != nil && c.Hypothesis.GateRule != nil &&
		c.Hypothesis.GateRule.Input == "host_path" &&
		(c.Hypothesis.GateRule.Match == "substring" || c.Hypothesis.GateRule.Match == "unanchored_regex")
}

func validateGateRule(rule *GateRule) error {
	if rule.Input != "host" && rule.Input != "host_path" && rule.Input != "url" {
		return bad("gate_rule.input须为host/host_path/url")
	}
	if rule.Match != "exact" && rule.Match != "anchored_regex" && rule.Match != "substring" && rule.Match != "unanchored_regex" {
		return bad("gate_rule.match须为exact/anchored_regex/substring/unanchored_regex")
	}
	if len(rule.BaseDomains) > 8 {
		return bad("gate_rule.base_domains最多8个")
	}
	for _, domain := range rule.BaseDomains {
		if domain == "" || len(domain) > 253 || domain != strings.ToLower(domain) || probeHostLikeToken.FindString(domain) != domain {
			return bad("gate_rule.base_domains须为实际白名单规则的规范小写基域")
		}
	}
	if rule.Input == "host_path" && (rule.Match == "substring" || rule.Match == "unanchored_regex") && len(rule.BaseDomains) == 0 {
		return bad("路径子串门禁须提供实际白名单base_domains，不能套用其他App域名")
	}
	return nil
}

var (
	probeHostLikeToken = regexp.MustCompile(`(?i)[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.[a-z]{2,}`)
	probeFileExtension = regexp.MustCompile(`(?i)\.(?:html?|xhtml|js|mjs|css|json|xml|txt|log|png|jpe?g|gif|svg|ico|webp|php\d?|aspx?|jsp|do|action|pdf|zip|apk|dex|so|bin|dat)\b`)
)

var probePageSuffix = regexp.MustCompile(probeFileExtension.String() + `$`)

func probePathDomains(p string) []string {
	clean := probeFileExtension.ReplaceAllString(p, "")
	return probeHostLikeToken.FindAllString(clean, -1)
}

// probePathHasLabelPrefixedHost reports a domain-like token with at least one
// label before the registered host, e.g. x.hdslb.com or www.bilibili.com.
func probePathHasLabelPrefixedHost(p string) bool {
	for _, token := range probePathDomains(p) {
		if strings.Count(token, ".") >= 2 {
			return true
		}
	}
	return false
}

// probePathHasBareHost reports a domain-like token without a leading label,
// e.g. bilibili.com in /bilibili.com/r1.
func probePathHasBareHost(p string) bool {
	for _, token := range probePathDomains(p) {
		if strings.Count(token, ".") == 1 {
			return true
		}
	}
	return false
}

func checkGateVariantMatrix(tx *sql.Tx, t Task, c ValidationCandidate, a ValidationAttempt, status string) error {
	if status != "not_reproduced" {
		return nil
	}
	if !mobileValidation(t) {
		return nil
	}
	if c.Hypothesis == nil {
		c.Hypothesis = hypothesisForCandidateTx(tx, t, c)
	}
	if !gateCandidateNeedsVariantMatrix(c) {
		return nil
	}
	if err := validateGateRule(c.Hypothesis.GateRule); err != nil {
		return err
	}
	probes, err := list[ProbeRecord](tx, "probe_server")
	if err != nil {
		return err
	}
	type caseInfo struct {
		path     string
		probeID  string
		call     *ProbeCall
		complete bool
	}
	cases := map[string]*caseInfo{}
	for _, p := range probes {
		if p.TaskID != t.ID || p.RunID != a.RunID || p.AttemptID != a.ID {
			continue
		}
		for _, pc := range p.Cases {
			cases[p.ID+"/"+pc.ID] = &caseInfo{path: pc.Path, probeID: p.ID, call: pc.Call}
		}
		rows, e := tx.Query(`SELECT body FROM records WHERE kind='probe_event'
			AND json_extract(body,'$.probe_id')=? AND json_extract(body,'$.attempt_id')=?
			AND json_extract(body,'$.run_id')=? AND json_extract(body,'$.kind')='case_complete'`, p.ID, a.ID, a.RunID)
		if e != nil {
			return e
		}
		for rows.Next() {
			var raw []byte
			if e = rows.Scan(&raw); e != nil {
				rows.Close()
				return e
			}
			var event ProbeEvent
			if e = json.Unmarshal(raw, &event); e != nil {
				rows.Close()
				return e
			}
			if event.TaskID != t.ID || !executionTimeAtOrAfter(event.CreatedAt, a.StartedAt) {
				continue
			}
			if info := cases[p.ID+"/"+event.CaseID]; info != nil {
				info.complete = true
			}
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
	}
	for _, domain := range c.Hypothesis.GateRule.BaseDomains {
		paired := false
		for labelID, label := range cases {
			if !label.complete || label.call == nil {
				continue
			}
			hasLabel := gatePathContainsDomain(label.path, domain, true)
			if !hasLabel {
				continue
			}
			for bareID, bare := range cases {
				if bareID == labelID || bare.probeID != label.probeID || !bare.complete || bare.call == nil || *bare.call != *label.call {
					continue
				}
				if gatePathContainsDomain(bare.path, domain, false) && !gatePathContainsDomain(bare.path, domain, true) {
					paired = true
				}
			}
		}
		if !paired {
			return bad("门禁矩阵未完成：缺少白名单" + domain + "在同一探针、同一调用契约下的独立label前缀与裸域对照case_complete；仅补此对照。环境不可用请如实记blocked及解除条件，不判未复现。")
		}
	}
	return nil
}

// Check the declared base domain first, before stripping a page suffix. This
// preserves real suffixes such as .do and multipart bases such as example.co.uk.
func gatePathContainsDomain(path, domain string, label bool) bool {
	if decoded, err := url.PathUnescape(path); err == nil {
		path = decoded
	}
	matches := func(token string) bool {
		if label {
			return token != domain && strings.HasSuffix(token, "."+domain)
		}
		return token == domain
	}
	for _, token := range probeHostLikeToken.FindAllString(strings.ToLower(path), -1) {
		if matches(token) || matches(probePageSuffix.ReplaceAllString(token, "")) {
			return true
		}
	}
	return false
}
