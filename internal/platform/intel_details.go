package platform

import (
	"baiz/internal/intelmeta"
	"encoding/json"
	"reflect"
	"strings"
	"time"
)

// IntelDetails separates discovery evidence from usefulness assessments. The
// value grade is a research judgement, never a vulnerability verdict.
type IntelDetails struct {
	AppSurface        *intelmeta.AppSurface `json:"app_surface,omitempty"`
	DiscoveryLocation string                `json:"discovery_location,omitempty"`
	DiscoveryMethod   string                `json:"discovery_method,omitempty"`
	ObservedAt        string                `json:"observed_at,omitempty"`
	Evidence          string                `json:"evidence,omitempty"`
	Purpose           string                `json:"purpose,omitempty"`
	ValueLevel        string                `json:"value_level,omitempty"`
	ValueReason       string                `json:"value_reason,omitempty"`
	Prerequisites     string                `json:"prerequisites,omitempty"`
	PotentialUse      string                `json:"potential_use,omitempty"`
	Limitations       string                `json:"limitations,omitempty"`
	NextValidation    string                `json:"next_validation,omitempty"`
}

func validateIntelDetails(details *IntelDetails) error {
	if details == nil {
		return nil
	}
	if err := intelmeta.ValidateSurface(details.AppSurface); err != nil {
		return bad(err.Error())
	}
	for _, field := range []struct {
		name  string
		value *string
		max   int
	}{{"发现位置", &details.DiscoveryLocation, 4000}, {"发现方式", &details.DiscoveryMethod, 4000}, {"发现时间", &details.ObservedAt, 80}, {"证据原文", &details.Evidence, 16000}, {"作用", &details.Purpose, 8000}, {"利用价值依据", &details.ValueReason, 8000}, {"使用前提", &details.Prerequisites, 8000}, {"潜在用途", &details.PotentialUse, 8000}, {"限制与反例", &details.Limitations, 8000}, {"下一步验证", &details.NextValidation, 8000}} {
		if len(*field.value) > field.max {
			return bad(field.name + "超出长度限制")
		}
	}
	details.ValueLevel = strings.ToLower(strings.TrimSpace(details.ValueLevel))
	if details.ValueLevel != "" && !map[string]bool{"unknown": true, "none": true, "low": true, "medium": true, "high": true}[details.ValueLevel] {
		return bad("利用价值等级仅支持 unknown / none / low / medium / high")
	}
	if details.ObservedAt != "" {
		if _, err := time.Parse(time.RFC3339, details.ObservedAt); err != nil {
			return bad("发现时间需为 RFC3339 格式；未知时留空")
		}
	}
	raw, _ := json.Marshal(details)
	if len(raw) > 48<<10 {
		return bad("情报详情最大 48 KiB")
	}
	return nil
}

// Compatible additions enrich the existing fact. Conflicting observations stay
// separate, so new evidence does not silently overwrite an earlier observation.
func mergeIntelDetails(old, incoming *IntelDetails) (*IntelDetails, bool, bool) {
	if incoming == nil {
		return old, false, false
	}
	result := IntelDetails{}
	if old != nil {
		result = *old
	}
	left, right := reflect.ValueOf(&result).Elem(), reflect.ValueOf(incoming).Elem()
	changed := false
	for i := 0; i < left.NumField(); i++ {
		if left.Field(i).Kind() != reflect.String {
			if right.Field(i).IsNil() {
				continue
			}
			if left.Field(i).IsNil() {
				left.Field(i).Set(right.Field(i))
				changed = true
				continue
			}
			merged, updated, conflict := mergeAppSurface(result.AppSurface, incoming.AppSurface)
			if conflict {
				return nil, false, true
			}
			if updated {
				result.AppSurface = merged
				changed = true
			}
			continue
		}
		a, b := left.Field(i).String(), right.Field(i).String()
		if b == "" || b == "unknown" && left.Type().Field(i).Name == "ValueLevel" {
			continue
		}
		missing := a == "" || a == "unknown" && left.Type().Field(i).Name == "ValueLevel"
		if !missing && a != b {
			return nil, false, true
		}
		if missing && a != b {
			left.Field(i).SetString(b)
			changed = true
		}
	}
	if !changed {
		return old, false, false
	}
	return &result, true, false
}

func intelDetailsPolicy() string {
	return `

## 详细情报记录（平台规则）
登记情报时使用 details 对象，资料充分时填写：discovery_location（实际文件/行号、类/方法、接口/参数、响应位置或运行事件）；discovery_method（实际工具、命令或采集方式）；observed_at（实际发现时间，RFC3339；未知留空）；evidence（相关原始片段、请求响应差异或日志，不能编造）；purpose（该组件、接口、配置或局部能力实际有什么作用）；value_level（unknown/none/low/medium/high，利用研究价值，不是漏洞严重度）；value_reason（为什么有价值、依赖哪些已知事实）；prerequisites（账号、对象、版本/会话/状态等条件）；potential_use（后续组合或最小验证的具体用途及效果范围）；limitations（反例、不可用条件与证据缺口）；next_validation（下一步最小只读验证、应观察什么与停止条件）。
明确区分实际观察与推断用途。只有推断时保留 unknown 或待确认，不把价值 high 解释成漏洞成立。单点合法能力仍保留为弱信号，不进入业务漏洞交付。秘密值按原文登记，使用 credential/token/secret 等类型以加密保存整条记录。模型 Provider/MCP 的运行认证参数不属于目标情报。
App 权限、过滤规则、JSAPI 等组合素材优先分别用 app_permission/filter_rule/jsapi/deeplink/exported_component/storage_rule/transport_rule/crypto_material 类型记录，details.app_surface 结构保留：kind、state（declared/observed/inferred/unknown）、package/version、entry/handler、permission/grant_state、bridge/name/signature、filter（mode/target/pattern/engine/match_mode/flags/decode_order/evaluation_order/on_match/on_miss）、inputs/outputs/prerequisites/related_intel_ids/endpoint_ids/evidence_ids。原始正则逐字保存，不改写为 Go 正则，也不执行；记录解码规范化、匹配方式和黑白名单先后，缺项保持未知。Manifest 声明权限不等于运行时授权，JSAPI 注册不等于任意页面可调，白名单命中不等于越权。保留合法能力、受保护结果和限制，不能只记漏洞；每项标明实际发现位置及样本绑定。可组合关系使用 research facts/conversion 的绑定与前置条件，证据缺失时 truth=unknown；由 capability-research 检索后提出待验证假设，不把组合推测当成已复现。执行角色通过 intel_submit 提交原始观察，唯一情报记录员整理归档，细节缺失不要求子 Agent 先填满模板。
任务内已存在相同事实时可继续 intel_submit 补充缺失详情；后端会合并无冲突补充，冲突观察另存，不抹掉原始依据。最终 intel_updates 与 weak_signals 使用同样的 details 结构。
能力组合研究属于当前任务中的 capability-research 子 Agent。若该角色已启用并在当前任务快照注册，主 Agent 在积累了可组合线索或验证反馈时按需派发，简报包含当前任务、相关情报 ID、研究问题、绑定和已知限制。子 Agent 将研究结果、补全情报 ID 和补证建议返回主线程，主 Agent 决定后续验证与路线，不单独启动研究项目，也不由子线程决定根任务结束。
`
}
