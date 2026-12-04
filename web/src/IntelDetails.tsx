import { Icon } from './Icon'
import type { AppSurface,IntelDetails } from './types'

export const valueLevels:Record<NonNullable<IntelDetails['value_level']>,string>={unknown:'待评估',none:'暂无明确价值',low:'低',medium:'中',high:'高'}
const fields=[
 ['discovery_location','发现位置','文件路径与行号、类/方法、接口/参数、响应位置或运行事件'],
 ['discovery_method','发现方式 / 工具','实际使用的工具、命令或采集步骤'],
 ['observed_at','实际发现时间（可选）','RFC3339，例如 2026-10-20T11:00:00+08:00；未知留空'],
 ['evidence','原始证据','相关源码、请求响应差异、日志或实际观察；保留原文'],
 ['purpose','具体作用','该组件、接口、配置、凭证或局部能力实际有什么作用'],
 ['value_reason','利用价值依据','为什么有研究价值，哪些事实支撑，哪些仍是推断'],
 ['prerequisites','使用前提','需要的账号、对象、版本、会话、状态与其他条件'],
 ['potential_use','后续组合 / 验证用途','可用于研究或最小验证什么问题，效果范围是什么'],
 ['limitations','限制与证据缺口','已知反例、不可用条件、尚未确认的部分'],
 ['next_validation','下一步验证','最小只读验证、预期观察、停止条件及所需材料'],
] as const

export function compactDetails(details:IntelDetails):IntelDetails|undefined {
 if(!details.app_surface&&!Object.entries(details).some(([key,value])=>key!=='value_level'&&typeof value==='string'&&value.trim()||key==='value_level'&&value&&value!=='unknown'))return undefined
 return Object.fromEntries(Object.entries(details).filter(([,value])=>value!==undefined&&value!=='')) as IntelDetails
}

export function IntelDetailsView({details}:{details:IntelDetails}){
 return <section className="intel-details-view" aria-label="发现位置与利用价值"><div className="intel-details-overview">{details.discovery_location&&<span><Icon name="file" size={14}/><code>{details.discovery_location}</code></span>}<span className="intel-value-level">利用研究价值：{valueLevels[details.value_level||'unknown']}</span></div>{details.app_surface&&<AppSurfaceView surface={details.app_surface}/>} {details.purpose&&<p className="intel-detail-purpose"><strong>作用</strong>{details.purpose}</p>}<details><summary>发现证据与利用价值分析<Icon name="chevron" size={14}/></summary><dl>{fields.filter(([key])=>details[key]&&key!=='purpose').map(([key,label])=><div key={key} className={key==='evidence'?'intel-detail-evidence':''}><dt>{label}</dt><dd>{key==='evidence'?<pre>{details[key]}</pre>:details[key]}</dd></div>)}</dl><p className="field-hint">价值等级用于研究排序，业务影响仍按独立证据与动态验证判定。</p></details></section>
}

export function IntelDetailsFields({details,onChange}:{details:IntelDetails;onChange:(details:IntelDetails)=>void}){
 return <details className="intel-details-editor"><summary><Icon name="file" size={16}/>发现位置、作用与利用价值</summary><div><p className="field-hint">分开保存实际观察与研究判断；未知部分留空或说明待确认。</p><div className="runtime-two">{fields.slice(0,3).map(([key,label,hint])=><label key={key}>{label}<input value={details[key]||''} maxLength={key==='observed_at'?80:4000} placeholder={hint} onChange={e=>onChange({...details,[key]:e.target.value})}/></label>)}<label>利用价值（研究判断）<select aria-label="利用价值（研究判断）" value={details.value_level||'unknown'} onChange={e=>onChange({...details,value_level:e.target.value as IntelDetails['value_level']})}>{Object.entries(valueLevels).map(([value,label])=><option key={value} value={value}>{label}</option>)}</select></label></div>{fields.slice(3).map(([key,label,hint])=><label key={key}>{label}<textarea rows={key==='evidence'?4:2} className={key==='evidence'?'runtime-code':undefined} value={details[key]||''} maxLength={key==='evidence'?16000:8000} placeholder={hint} onChange={e=>onChange({...details,[key]:e.target.value})}/></label>)}</div></details>
}

const surfaceKinds:Record<string,string>={permission:'App 权限',filter_rule:'过滤规则',jsapi:'JSAPI',deeplink:'深链入口',component:'组件能力',storage:'存储规则',transport:'网络规则',crypto:'加解密素材',other:'其他能力'}
const surfaceStates:Record<string,string>={declared:'静态声明',observed:'已观察',inferred:'推断',unknown:'待确认',granted:'已授权',denied:'已拒绝'}
export function AppSurfaceView({surface:s}:{surface:AppSurface}){
 const fields:[string,string|undefined][]=[['App / 版本',[s.package,s.version].filter(Boolean).join(' · ')],['入口',s.entry],['处理位置',s.handler],['权限',s.permission],['权限状态',s.grant_state?surfaceStates[s.grant_state]:undefined],['桥对象',s.bridge],['方法 / 能力',s.name],['参数与回调签名',s.signature],['输入',s.inputs?.join('；')],['输出 / 能力',s.outputs?.join('；')],['前置条件',s.prerequisites?.join('；')]]
 const f=s.filter
 return <details className="intel-app-surface"><summary>{surfaceKinds[s.kind]||s.kind}<span>{surfaceStates[s.state||'unknown']}</span><Icon name="chevron" size={14}/></summary><dl>{fields.filter(([,v])=>v).map(([k,v])=><div key={k}><dt>{k}</dt><dd>{v}</dd></div>)}</dl>{f&&<div className="intel-filter-rule"><dl>{[['名单类型',({allowlist:'白名单',denylist:'黑名单',mixed:'黑白名单组合',unknown:'待确认'} as Record<string,string>)[f.mode||'unknown']],['过滤对象',f.target],['正则引擎',f.engine],['匹配方式',f.match_mode],['Flags',f.flags],['解码 / 规范化顺序',f.decode_order?.join(' → ')],['检查先后与短路',f.evaluation_order],['匹配后',f.on_match],['未匹配',f.on_miss]].filter(([,v])=>v).map(([k,v])=><div key={k}><dt>{k}</dt><dd>{v}</dd></div>)}</dl>{f.pattern&&<div><strong>原始规则 / 正则</strong><pre>{f.pattern}</pre></div>}</div>}<dl>{[['关联情报',s.related_intel_ids],['关联端点',s.endpoint_ids],['宿主证据',s.evidence_ids]].filter(([,v])=>v?.length).map(([k,v])=><div key={String(k)}><dt>{k}</dt><dd>{(v as string[]).join(' · ')}</dd></div>)}</dl><p className="field-hint">权限声明、桥注册与组合用途均需按前提核对，不代表漏洞已成立。</p></details>
}
