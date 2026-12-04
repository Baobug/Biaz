package platform

import (
	"baiz/internal/research"
	"database/sql"
	"net/http"
)

type ResearchPlan struct {
	ProjectID     string   `json:"project_id"`
	TaskID        string   `json:"task_id"`
	ConversionIDs []string `json:"conversion_ids"`
}

func (s *Store) EvaluateResearch(plan ResearchPlan) (research.Result, error) {
	if err := s.transaction(func(tx *sql.Tx) error { _, _, err := contextInTx(tx, plan.ProjectID, plan.TaskID, false); return err }); err != nil {
		return research.Result{}, err
	}
	items, err := s.TaskIntelligence(plan.ProjectID, plan.TaskID)
	if err != nil {
		return research.Result{}, err
	}
	entries := []research.Entry{}
	for _, item := range items {
		if item.Research != nil {
			entries = append(entries, research.Entry{ID: item.ID, Name: item.Name, Source: item.Source, Research: item.Research})
		}
	}
	result, err := research.Evaluate(entries, plan.ConversionIDs)
	if err != nil {
		return result, bad(err.Error())
	}
	return result, nil
}

func (s *Store) registerResearchRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/intelligence/research/evaluate", func(w http.ResponseWriter, r *http.Request) {
		var plan ResearchPlan
		if !jsonBody(w, r, &plan) {
			return
		}
		result, err := s.EvaluateResearch(plan)
		respond(w, 200, result, err)
	})
}

func (rt *RuntimeIntegration) handleResearchEvaluate(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var plan ResearchPlan
	if !jsonBody(w, r, &plan) {
		return
	}
	if plan.ProjectID != "" || plan.TaskID != "" {
		reply(w, 400, map[string]string{"error": "研究范围由任务会话确定"})
		return
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.revoked {
		respond(w, 400, nil, bad("研究会话已结束"))
		return
	}
	plan.ProjectID, plan.TaskID = session.projectID, session.taskID
	result, err := rt.store.EvaluateResearch(plan)
	respond(w, 200, result, err)
}

func researchPolicy() string {
	return `

## 弱信号资产化与类型化能力转换（平台规则）
单点合法能力、低危告警、被否定的候选和未补齐证据的观察均可保留为情报，不按扫描器严重度丢弃，也不直接作为业务漏洞交付。用 intel_submit 的 research.kind=weak_signal 登记观察及可复用事实，kind=capability 登记转换。两种研究记录都不进入 findings；只有另行取得业务边界突破、影响和动态证据的问题才能形成独立的业务候选。fact true 仅表示该局部能力被实际观察，不等于漏洞。扫描器告警和严重度不是能力成立的证明，未实测的推断必须保留 unknown。
能力必须明确“谁 actor + 对象 object + version/session/state + scope”。不知道的字段留空；n/a 仅用于确认不适用，不能代替未知。事实用 facts:[{atom:{type,actor,object,version,session,state,scope},truth:"true|false|unknown"}]。research.truth 表示观察/规则是否已有来源支持，缺省 unknown；观察未成立时其 facts 不可作为真前提。保留 source、source_severity 与已有 evidence_ids，来源严重度不是过滤条件。
转换用 conversion:{input:{actor,object,version,session,state},output?:{...},effect_scope,requires:{op:"atom",atom:{...}} 或 {op:"and|or",terms:[...]},add:[atom],remove:[atom],consume:[atom]}。output 缺省沿用 input；状态或会话变化必须显式写 output，效果主体/对象/上下文和范围必须匹配声明。条件与消耗能力必须匹配 input，不能借用别的账号、对象、版本、会话或状态。add 获得能力，remove 撤销能力，consume 消耗单次资源，禁止在同一转换中对同一原子做冲突操作。
三值逻辑：AND 有 false 则 false，全 true 才 true，其余 unknown；OR 有 true 则 true，全 false 才 false，其余 unknown。缺失事实、上下文或互相冲突的观察均为 unknown，不能自动当 true，也不能因为没发现就当 false。只有规则、条件、上下文和消耗资源全部成立才可在虚拟状态中应用效果。
先 intel_list 读取当前任务，再用 intel_evaluate 提交有序 conversion_ids 做确定性条件推演。它只读情报并计算虚拟状态，不执行目标请求、不补造事实、不改变真实账号/会话。simulated=true、deliverable=false；推演成功不等于动态验证或业务漏洞。保留 unknown 的最小补证条件，不能把研究推演结果回写成已观察事实形成自证循环。工具不可用时在 intel_updates 中保留结构化 research，不编造推演成功。
`
}
