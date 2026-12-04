import {useState} from 'react'
import {Icon} from './Icon'
import {confirmedTaskFindings,findingOutcomeText,shortOutcomeText} from './taskOutcome'
import type {Task} from './types'

const levels:Record<string,string>={critical:'严重',high:'高危',medium:'中危',low:'低危',info:'提示'}
const criterionStates:Record<string,string>={met:'已满足',gap:'待补证',blocked:'条件阻塞',not_applicable:'不适用'}

export default function TaskOutcomeSummary({task,onViewFindings}:{task:Task;onViewFindings?:()=>void}){
 const [expanded,setExpanded]=useState(false)
 const findings=confirmedTaskFindings(task)
 return <section className="task-outcome-summary" aria-label="任务结果摘要">
  <header><div><Icon name="check" size={16}/><strong>{findings.length?`已确认 ${findings.length} 项漏洞`:'本次验收已完成'}</strong></div><span>{task.goal_review?.status==='achieved'?'验收目标已达成':'剩余验收待完成'}</span></header>
  {findings.length?<ul className="task-outcome-findings">{findings.slice(0,2).map(f=>{const text=findingOutcomeText(task,f);return <li key={f.id}><div className="task-outcome-title"><span>{levels[f.severity]||f.severity}</span><h3>{f.title}</h3></div>{text?<p>{shortOutcomeText(text)}</p>:<p className="task-outcome-missing">触发方式与危害详见该发现的原始记录。</p>}</li>})}</ul>:<p className="task-outcome-empty">{task.mode==='simulation'?'当前为模拟结果，不代表真实目标存在漏洞。':'暂无已确认漏洞登记，完整验收结论见下方详情。'}</p>}
  <footer><details onToggle={e=>setExpanded(e.currentTarget.open)}><summary>完整验收与后续建议<Icon name="chevron" size={13}/></summary>{expanded&&<div className="task-outcome-review"><p>{task.goal_review?.summary||task.validation?.summary||'未记录完整验收说明。'}</p>{!!task.goal_review?.criteria?.length&&<ul>{task.goal_review.criteria.map((c,i)=><li key={i}><strong>{criterionStates[c.status]||c.status} · {c.requirement}</strong><p>{c.detail}</p></li>)}</ul>}{!!task.goal_review?.next_actions?.length&&<><strong>后续建议</strong><ul>{task.goal_review.next_actions.map((action,i)=><li key={i}>{action}</li>)}</ul></>}</div>}</details>{!!findings.length&&onViewFindings&&<button type="button" onClick={onViewFindings}>{findings.length>2?`查看全部 ${findings.length} 项发现`:'查看发现详情'}<Icon name="arrow" size={13}/></button>}</footer>
 </section>
}
