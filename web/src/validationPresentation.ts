import type {Task} from './types'
import {confirmedTaskFindings} from './taskOutcome'

export type ValidationCandidate=NonNullable<Task['validation']>['candidates'][number]
export type ValidationGroup='reproduced'|'not_reproduced'|'limited'|'pending'
export const validationGroups:{key:ValidationGroup;label:string;hint:string}[]=[
 {key:'reproduced',label:'已复现',hint:'已记录复现结果，漏洞确认以宿主验收为准。'},
 {key:'not_reproduced',label:'未复现',hint:'在本次测试条件下未复现，不代表所有条件下都安全。'},
 {key:'limited',label:'验证受限',hint:'保留缺失前提、范围限制及继续验证的条件。'},
 {key:'pending',label:'待完成',hint:'尚未取得完整验证结论。'},
]
export function candidateGroup(status:string):ValidationGroup{
 return status==='reproduced'?'reproduced':status==='not_reproduced'?'not_reproduced':status==='blocked'?'limited':'pending'
}

// Titles are a display index. Original labels, IDs and complete text stay in
// the expandable record; this never rewrites stored facts or credentials.
export function conciseTaskTitle(raw:string|undefined,fallback:string,max=40){
 let title=(raw||'').replace(/\*\*|^\s*#+\s*/g,'').trim()
 title=title.replace(/\b(?:intel|board|finding|candidate|runtime_run|task|project|attempt|probe_event|command|flow|ui_action|ui_snapshot)_[a-z0-9_-]{6,}\b/gi,'')
 title=title.replace(/(?:[（(][^）)\n]*[）)])/g,'').split(/[\n：]/)[0].replace(/^[\s·:：—-]+|[\s·:：—-]+$/g,'').trim()
 if(!title||/^(?:研究线索|组合假设|候选|验证记录|情报记录|待核实线索)$/.test(title))return fallback
 const chars=Array.from(title);return chars.length>max?chars.slice(0,max).join('')+'…':title
}

export function validationPresentation(task:Task){
 const validation=task.validation
 const candidates=validation?.candidates||[]
 const counts:Record<ValidationGroup,number>={reproduced:0,not_reproduced:0,limited:0,pending:0}
 for(const c of candidates)counts[candidateGroup(c.status)]++
 const achieved=task.goal_review?.status==='achieved'
 const gaps=achieved?[]:(task.goal_review?.criteria||[]).filter(c=>c.status==='gap'||c.status==='blocked')
 let label='',tone='neutral',description=''
 if(achieved){label=counts.limited?'目标已达成 · 部分候选受限':'目标已达成';tone='achieved';description=counts.limited?'当前验收目标已满足，受限路线及继续验证条件保留在下方。':'当前验收目标已满足，具体复现结果见下方。'}
 else if(task.goal_review?.status==='waiting_user'){label='等待人工条件';tone='waiting';description='尚有人工前提未满足，具体条件见验收说明。'}
 else if(gaps.length){label='仍有验收缺口';tone='waiting';description=`${gaps.length} 项验收条件尚未满足，请先查看具体缺口。`}
 else if(validation?.status==='completed'&&!candidates.length){label='无需补充验证';description='主模块没有待复现候选，本阶段无需执行；这不代表所有功能均已验证。'}
 else if(validation?.status==='pending'){label='等待主模块';description='主模块完成后生成待验证清单。'}
 else if(validation?.status==='queued'){label='等待验证';description='验证阶段已排队，等待执行。'}
 else if(validation?.status==='running'){label='验证中';tone='running';description='正在核对候选，尚未形成最终验收结论。'}
 else if(validation?.status==='blocked'){label=counts.pending?'仍有待完成项':counts.limited?'部分候选受限':'验证条件待补齐';tone='waiting';description=counts.pending?`${counts.pending} 项候选尚未取得完整结论，具体条件见下方。`:counts.limited?'部分路线缺少继续验证的前提，请展开查看限制。':validation.agent_ready===false?'专属验证角色尚未就绪，请在设置中检查安装及启用状态。':'当前验证前提尚未齐备，具体原因保留在验证说明中。'}
 else if(counts.pending){label='仍有待完成项';tone='waiting';description='部分候选尚未取得完整结论，任务目标仍需验收。'}
 else {label=validation?.status==='failed'?'验证执行失败':validation?.status==='cancelled'?'验证已取消':'已记录结果';description='候选处理结果已保留，是否达成目标以任务验收为准。'}
 const confirmed=confirmedTaskFindings(task).length
 if(!achieved&&confirmed){label=`已确认 ${confirmed} 项 · 任务待完成`;description=`已确认的漏洞与证据已保留。${description}`}
 return {counts,achieved,gaps,label,tone,description}
}
