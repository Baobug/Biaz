package platform

import (
	"baiz/internal/device"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

type TaskSampleIdentity struct {
	SampleID string `json:"sample_id"`
	SHA256   string `json:"sha256"`
	// Name and Size describe the stored sample file; a report fills them at
	// collection time and they are not part of the persisted manifest facts.
	Name string `json:"name,omitempty"`
	Size int64  `json:"size,omitempty"`
	device.APKIdentity
	Error string `json:"error,omitempty"`
}

func (rt *RuntimeIntegration) prepareSampleFacts(workspace string, t Task, samples []Sample) ([]TaskSampleIdentity, error) {
	facts := []TaskSampleIdentity{}
	for _, sample := range samples {
		fact := TaskSampleIdentity{SampleID: sample.ID, SHA256: sample.SHA256}
		// workspaceSample has already checked SHA256 before this preparation.
		identity, err := device.ReadAPKIdentity(filepath.Join(workspace, sample.ID+".blob"))
		if err != nil {
			fact.Error = "Manifest 身份未核验；不能从下载URL或文件名推断版本"
		} else {
			fact.APKIdentity = identity
		}
		facts = append(facts, fact)
	}
	raw, err := json.MarshalIndent(facts, "", "  ")
	if err != nil {
		return nil, err
	}
	if err = workspaceWrite(workspace, "sample-facts.json", raw); err != nil {
		return nil, err
	}
	err = rt.store.transaction(func(tx *sql.Tx) error {
		current, e := get[Task](tx, "task", t.ID)
		if e != nil {
			return e
		}
		if current.ProjectID != t.ProjectID {
			return errNotFound
		}
		current.SampleIdentities = facts
		return save(tx, "task", t.ID, current)
	})
	return facts, err
}

func validationCounts(t Task) map[string]int {
	counts := map[string]int{"reproduced": 0, "not_reproduced": 0, "blocked": 0, "unverified": 0, "pending": 0, "running": 0}
	if t.Validation != nil {
		for _, c := range t.Validation.Candidates {
			counts[c.Status]++
		}
	}
	return counts
}
func taskReportFacts(t Task) string {
	var b strings.Builder
	b.WriteString("\n## 平台核验事实\n\n以下版本来自样本 Manifest；下载记录不能代替已安装版本或样本身份。Agent 正文存在冲突时，以本节及实际证据为准。\n")
	for _, f := range t.SampleIdentities {
		if f.Error != "" {
			fmt.Fprintf(&b, "\n- 样本 `%s`：身份未核验。\n", f.SampleID)
			continue
		}
		fmt.Fprintf(&b, "\n- 样本 `%s` · 包名 `%s` · versionName `%s` · versionCode `%s` · SHA256 `%s`。\n", f.SampleID, f.Package, strings.ReplaceAll(f.VersionName, "`", ""), f.VersionCode, f.SHA256)
	}
	if t.Validation != nil {
		c := validationCounts(t)
		fmt.Fprintf(&b, "\n宿主候选统计：%d 项；局部现象复现 %d、未复现 %d、受阻 %d、未验证 %d、待处理 %d、执行中 %d。局部现象复现不等于漏洞成立。\n", len(t.Validation.Candidates), c["reproduced"], c["not_reproduced"], c["blocked"], c["unverified"], c["pending"], c["running"])
	}
	return b.String()
}
