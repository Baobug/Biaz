package platform

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

func (s *Store) FollowUp(taskID, message string) (Task, error) {
	var out Task
	message = strings.TrimSpace(message)
	if message == "" || len(message) > 8000 {
		return out, bad("追问内容必填且最多 8000 字节")
	}
	e := s.transaction(func(tx *sql.Tx) error {
		var e error
		out, e = get[Task](tx, "task", taskID)
		if e != nil {
			return e
		}
		if _, _, e = contextInTx(tx, out.ProjectID, out.ID, true); e != nil {
			return e
		}
		answer := fmt.Sprintf("模拟助手：本回答由确定性的任务事实摘要生成，未调用 AI 模型。任务当前状态为 %s，任务图 v%d，已登记 %d 条证据、%d 项发现。", out.Status, out.GraphVersion, len(out.Evidence), len(out.Findings))
		for _, f := range out.Findings {
			answer += "\n发现：" + f.Title + "；判定：" + f.Verdict + "；证据：" + strings.Join(f.EvidenceIDs, ", ")
		}
		answer += "\n验证限制：所有执行均来自内置合成场景，未测试真实目标、代码或设备；需要接入真实隔离执行工具后重新验证。情报与凭证按原值展示及提供给各 Agent。"
		if out.Mode == "native" {
			answer = fmt.Sprintf("任务事实摘要（未发起新的模型调用）：状态 %s，%d 条执行记录、%d 个待复核候选。\n", out.Status, len(out.Evidence), len(out.Findings))
			for _, ev := range out.Evidence {
				answer += "\n" + ev.Title + "\n" + ev.Content
			}
			answer += "\n此追问入口目前提供已保存事实摘要；动态验证状态以模块执行记录为准。"
		}
		out.Messages = append(out.Messages, Message{Role: "user", Content: message, CreatedAt: now()}, Message{Role: "assistant", Content: answer, CreatedAt: now()})
		out.UpdatedAt = now()
		if e = save(tx, "task", out.ID, out); e != nil {
			return e
		}
		out, e = taskWithQueuePosition(tx, out.ID)
		return e
	})
	return out, e
}
func knowledgeForTask(t Task) Knowledge {
	if t.Mode == "native" {
		return Knowledge{ID: "knowledge_" + t.ID, ProjectID: t.ProjectID, TaskID: t.ID, Category: "任务执行记录", Topic: moduleName(t.Module), Title: t.Name + "（任务案例）", Content: t.Report, CreatedAt: now()}
	}
	category := "Web 与 API"
	topic := "身份认证与对象权限"
	title := "多角色对象访问的动态验证方法（模拟案例）"
	steps := "1. 从授权入口建立接口和角色关系。\n2. 为两个角色准备已授权的合成测试对象。\n3. 保留基线与测试角色的访问差异。\n4. 关联静态候选与动态证据，明确覆盖限制。"
	if t.Module == "reverse" {
		category = "移动与逆向"
		topic = "本地信任边界与凭证风险"
		title = "客户端 E1–E4 证据与生产条件复验（模拟案例）"
		steps = "1. 测绘投递入口、边界、凭证/私有数据与 App UID 候选能力点。\n2. 分别记录 E1–E4 的证据、断点和环境，读取不等于泄露。\n3. 实验室 Root/ADB 仅用于定位，不补入最终利用链。\n4. 按当前任务目标核对授权测试环境、自有账号及真实影响；仅明确要求时补生产复验，无影响证据保持假设。"
	}
	if t.Module == "both" {
		category = "移动与服务端"
		topic = "双端协同验证"
		title = "服务端权限与客户端资源的双端验证（模拟案例）"
		steps = "1. 分别登记授权服务端入口与客户端样本/入口。\n2. 服务端建立角色与对象访问假设，并记录合成角色访问差异。\n3. 客户端追踪资源与固件线索，并记录合成运行时完整性差异。\n4. 每端分别保留静态依据和动态验证证据，两端均完成后形成共享报告。"
	}
	dynamicEvidence := []string{}
	for _, e := range t.Evidence {
		if strings.HasSuffix(e.ID, "_evidence_dynamic") {
			origin := e.Module
			if origin == "" {
				origin = t.Module
			}
			dynamicEvidence = append(dynamicEvidence, moduleName(origin)+"："+e.ID)
		}
	}
	if len(dynamicEvidence) == 0 {
		dynamicEvidence = append(dynamicEvidence, t.ID+"_evidence_dynamic")
	}
	content := fmt.Sprintf("## 原理与适用条件\n\n%s。此条目来自 Baiz 内置模拟场景，只用于演示知识沉淀结构。\n\n## 方法与验证\n\n%s\n\n## 实战案例与来源\n\n- 来源任务：%s\n- 任务图版本：v%d\n- 模拟验证证据：%s\n- 结论：模拟验证通过（verified_simulation）；不证明真实目标存在漏洞。\n\n## 失败与限制\n\n真实目标、设备、模型和工具未接入。未验证假设不得当作真实漏洞结论。凭证与原始观察保留原值和来源。", topic, steps, t.ID, t.GraphVersion, strings.Join(dynamicEvidence, "；"))
	content += "\n\n## 方法论与待完成验证\n\n"
	for _, module := range selectedModules(t) {
		if module == "reverse" {
			content += auditPolicy().ClientAcceptance
		} else {
			content += auditPolicy().BackendAcceptance
		}
		content += "\n\n"
	}
	content += "当前没有生产环境 harm token，E4 保持待验证。"
	return Knowledge{ID: "knowledge_" + t.ID, ProjectID: t.ProjectID, TaskID: t.ID, Category: category, Topic: topic, Title: title, Content: content, CreatedAt: now()}
}
func (s *Store) CreateKnowledge(taskID string) (Knowledge, error) {
	var out Knowledge
	e := s.transaction(func(tx *sql.Tx) error {
		t, e := get[Task](tx, "task", taskID)
		if e != nil {
			return e
		}
		if _, _, e = contextInTx(tx, t.ProjectID, t.ID, true); e != nil {
			return e
		}
		if t.Status != "completed" {
			return &Error{409, "仅已完成任务可以沉淀知识"}
		}
		var previous []byte
		e = tx.QueryRow("SELECT body FROM records WHERE kind='knowledge' AND json_extract(body,'$.task_id')=? LIMIT 1", t.ID).Scan(&previous)
		if e == nil {
			return json.Unmarshal(previous, &out)
		}
		if e != sql.ErrNoRows {
			return e
		}
		out = knowledgeForTask(t)
		return save(tx, "knowledge", out.ID, out)
	})
	return out, e
}
func (s *Store) Publish(knowledgeID string) (Knowledge, error) {
	var out Knowledge
	e := s.transaction(func(tx *sql.Tx) error {
		var e error
		out, e = get[Knowledge](tx, "knowledge", knowledgeID)
		if e != nil {
			return e
		}

		// Compatibility for older clients: stored knowledge is already usable.
		return nil
	})
	return out, e
}
