package platform

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var reportVersionNumber = regexp.MustCompile(`[0-9]+\.[0-9]+(?:\.[0-9]+){0,2}`)

// Conservative textual checks flag explicit version/count conflicts. They do
// not rewrite the original narrative or confer a vulnerability verdict.
func reportFactIssues(raw string, t Task) []string {
	issues := []string{}
	for _, line := range strings.Split(raw, "\n") {
		if !strings.Contains(line, "样本") && !strings.Contains(line, "versionName") {
			continue
		}
		for _, fact := range t.SampleIdentities {
			if fact.VersionName == "" || fact.Error != "" || !strings.Contains(line, fact.Package) {
				continue
			}
			for _, version := range reportVersionNumber.FindAllString(line, -1) {
				if version != fact.VersionName {
					issues = append(issues, "样本行包含与 Manifest 不同的版本 "+version+"；实际样本版本为 "+fact.VersionName+"，请复核是否混用了下载记录。")
					break
				}
			}
		}
	}
	if t.Validation != nil && len(t.Validation.Candidates) > 0 {
		counts := validationCounts(t)
		for _, pattern := range []struct{ key, pattern, label string }{
			{"reproduced", `([0-9]+)\s*(?:项|个)\s*(?:局部现象)?复现`, "局部现象复现"},
			{"not_reproduced", `([0-9]+)\s*(?:项|个)[^，。\n]{0,30}未复现`, "未复现"},
			{"blocked", `([0-9]+)\s*(?:项|个)[^，。\n]{0,40}(?:blocked|受阻|阻塞)`, "受阻"},
		} {
			for _, m := range regexp.MustCompile(pattern.pattern).FindAllStringSubmatch(raw, -1) {
				n, _ := strconv.Atoi(m[1])
				if n != counts[pattern.key] {
					issues = append(issues, fmt.Sprintf("正文%s数量为%d，宿主记录为%d；以逐项验证记录为准。", pattern.label, n, counts[pattern.key]))
					break
				}
			}
		}
	}
	if len(issues) > 16 {
		issues = issues[:16]
	}
	return issues
}
