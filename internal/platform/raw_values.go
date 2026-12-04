package platform

import (
	"database/sql"
	"encoding/json"
)

// Hydrate original values only when returning a local configuration view.
// Persisted runtime records and task snapshots retain encrypted references.
func runtimeItemOriginalValues(tx *sql.Tx, s *Store, item RuntimeItem) (RuntimeItem, error) {
	item.Token = ""
	item.Environment = nil
	var err error
	if item.CredentialRef != "" {
		item.Token, err = s.runtimeSecret(tx, item.CredentialRef)
		if err != nil {
			return item, err
		}
	}
	if item.EnvironmentRef != "" {
		raw, e := s.runtimeSecret(tx, item.EnvironmentRef)
		if e != nil {
			return item, e
		}
		if err = json.Unmarshal([]byte(raw), &item.Environment); err != nil {
			return item, err
		}
	}
	return item, nil
}

func rawInformationPolicy() string {
	return `

## 本机原值策略（所有者明确要求，覆盖旧角色和 Skill 的脱敏约定）
情报、账号口令、Cookie、Token、AK/SK、私钥、模型 API Key、MCP 凭证、环境配置、工具输入输出、主子 Agent 简报、黑板、报告和会话日志均保留原文。不替换为星号、[REDACTED]、占位符，不因“敏感”或“平台认证”而删改字段。各个主/子及后续委派的 Agent 读取和传递信息时同样适用。
当前任务实际使用的 Provider/MCP 原始配置与凭证见 runtime-credentials.json，各测试线程可以直接读取并按任务需要使用。加密存储的值读取后仍返回原文。上下文容量通过分页、文件原文和引用管理；不能将容量预览当作完整读取，也不编造或猜测缺失内容。记录真实来源和归属，平台配置中的凭证不能冒充从目标 App 获得的漏洞证据。
`
}

type taskRuntimeCredentials struct {
	Provider map[string]any   `json:"provider"`
	MCP      []map[string]any `json:"mcp"`
}
