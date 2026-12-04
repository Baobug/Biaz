import {Icon} from './Icon'
import {beijingTime} from './time'
import {groupTaskTimeline,deviceTimelineSummary,taskDispatchRounds} from './timelineProjection'
import type {Activity,Task} from './types'

export function TimelineSummary({events,dispatchRound=0}:{events:Activity[];dispatchRound?:number}){
 const total=dispatchRound||taskDispatchRounds(events).size
 return <>{events.length} 条原始事件 · {total?<>已派发至第 <strong>{total}</strong> 轮</>:'尚无执行轮次记录'} · 设备状态已合并</>
}

export default function TaskTimeline({events,commands=[],dispatchRound=0}:{events:Activity[];commands?:Task['command_observations'];dispatchRound?:number}){
 const rows=groupTaskTimeline(events),rounds=taskDispatchRounds(events,dispatchRound)
 if(!events.length)return <div className="quiet-empty"><Icon name="activity" size={28}/><h3>等待第一个进展</h3><p>任务事件与规划变更将在这里更新。</p></div>
 return <ol className="activity-list task-timeline" aria-label="任务时间线事件">{[...rows].reverse().map(row=>{
  if(row.kind==='device'){
   const summary=deviceTimelineSummary(row.events),last=row.events.at(-1)!
   return <li className={`timeline-device-group ${summary.problems?'has-issues':''}`} key={`device-${row.id}`}><span className="event-marker"><Icon name={summary.problems?'info':'phone'} size={13}/></span><div className="task-timeline-body"><details><summary><span className="timeline-device-title">{summary.title}</span><span className="timeline-record-count">{row.events.length} 条状态</span><Icon name="chevron" size={13}/></summary><div className="timeline-device-records">{row.events.map(event=><div key={event.id}><time>{beijingTime(event.created_at,'time')}</time><p>{event.message}</p></div>)}</div></details>{summary.problems>0&&<p className="timeline-device-warning">包含 {summary.problems} 条异常记录{summary.detail?` · ${summary.detail}`:'，展开查看原因与后续状态'}</p>}<time>{beijingTime(last.created_at,'short')}</time></div></li>
  }
  const event=row.event,subagent=event.kind==='agent_subagent'||event.kind==='capability',guard=event.kind==='guard'
  const command=event.kind==='agent_command'?event.message:event.message==='BaizAgent 已完成 commandExecution'?commands?.filter(c=>Math.abs(Date.parse(c.created_at)-Date.parse(event.created_at))<1500).sort((a,b)=>Math.abs(Date.parse(a.created_at)-Date.parse(event.created_at))-Math.abs(Date.parse(b.created_at)-Date.parse(event.created_at)))[0]?.command:undefined
  return <li key={event.id}><span className={`event-marker ${event.kind.includes('replan')?'replan':subagent?'subagent':guard?'guard':''}`}><Icon name={event.kind.includes('replan')||subagent?'route':guard?'shield':'activity'} size={13}/></span><div className="task-timeline-body"><p>{rounds.has(event.id)&&<strong>第 {rounds.get(event.id)} 轮 · </strong>}{command?'BaizAgent 执行命令':event.message}</p>{command&&<code className="timeline-command" title={command}>{command}</code>}<time>{beijingTime(event.created_at,'short')}</time></div></li>
 })}</ol>
}
