import {beijingTime} from './time'
import { useEffect, useState } from 'react'
import { api } from './api'
import { Icon } from './Icon'
import { packetView, replayAvailable } from './TrafficPacket'
import TrafficReplay from './TrafficReplay'
import type { Task } from './types'
import type { TrafficDetail } from './TrafficPage'
import './traffic-replay.css'

function ReportPacket({id,note,task,onReplay}:{id:string;note?:string;task:Task;onReplay:(detail:TrafficDetail)=>void}){
 const [open,setOpen]=useState(false),[detail,setDetail]=useState<TrafficDetail|null>(null),[error,setError]=useState('')
 useEffect(()=>{if(!open)return;let active=true;api<TrafficDetail>(`/api/traffic/${encodeURIComponent(id)}?${new URLSearchParams({project_id:task.project_id,task_id:task.id})}`).then(value=>{if(active){setDetail(value);setError('')}}).catch(reason=>{if(active)setError(reason.message)});return()=>{active=false}},[open,id,task.project_id,task.id])
 return <details className="report-packet" open={open} onToggle={e=>setOpen(e.currentTarget.open)}><summary><Icon name="activity" size={17}/><span><strong>{note||'HTTP 报文证据'}</strong><code>{id}</code></span><Icon name="chevron" size={16}/></summary>{open&&(error?<p className="field-error" role="alert">{error}</p>:detail?<div className="report-packet-body"><div className="report-packet-actions"><span>{detail.method} · {detail.status} · {beijingTime(detail.started_at,'full')}</span><button className="button" disabled={!replayAvailable(detail)} onClick={()=>onReplay(detail)}><Icon name="refresh" size={15}/>重放请求</button></div><p className="field-hint">{detail.representation}{detail.request.truncated||detail.response.truncated?'；捕获正文有截断，不能作为完整包交付。':''}</p><h3>REQUEST</h3><pre tabIndex={0}>{packetView(detail,'request')}</pre><h3>RESPONSE</h3><pre tabIndex={0}>{packetView(detail,'response')}</pre><a className="inline-link" href={`?project=${encodeURIComponent(task.project_id)}&task=${encodeURIComponent(task.id)}&flow=${encodeURIComponent(id)}#traffic`}>打开流量审计</a></div>:<p role="status">正在读取完整报文…</p>)}</details>
}
export default function ReportTraffic({task}:{task:Task}){
 const [replay,setReplay]=useState<TrafficDetail|null>(null)
 if(!task.report_traffic?.length)return null
 return <section className="report-traffic" aria-label="报告报文证据"><div className="report-traffic-heading"><h2>HTTP 请求与响应证据</h2><span>{task.report_traffic.length} 条报文</span></div><p>直接读取已保存的 Header、Cookie 与正文，保留完整性状态。导出 Markdown 同样包含这些报文；可在这里重新发送请求进行复核。</p>{task.report_traffic.map(ref=><ReportPacket key={ref.id} id={ref.id} note={ref.note} task={task} onReplay={setReplay}/>)}{replay&&<TrafficReplay key={replay.id} detail={replay} onClose={()=>setReplay(null)}/>}</section>
}
