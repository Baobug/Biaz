import {ExpandableText} from './UIDisclosure'
import {beijingTime} from './time'
import {taskDisplayStatus} from './taskStatus'
import TokenUsageSummary from './TokenUsageSummary'
import type {TokenUsage} from './types'
import './execution-controls.css'
import {useEffect, useRef, useState, type ReactNode} from 'react'
import {api} from './api'
import {Icon} from './Icon'
import type {Finding,Task,Activity} from './types'
import {IntegrationError} from './IntegrationUI'
import './overview.css'
export const validationLabels:Record<string,string>={pending:'待动态验证',blocked:'验证受阻',performed:'已动态验证 · 待复核',verified:'动态验证通过',not_reproduced:'动态验证未复现',simulated:'模拟验证'}
type Discovery=Finding&{task_id:string;task_name:string;project_id:string;project_name:string;mode:string;dynamic_status:string;created_at:string}
export type OverviewData={token_usage?:TokenUsage;tasks:Record<string,number>;findings:number;confirmed:number;dynamic_tested:number;pending:number;simulated:number;knowledge:number;severity:Record<string,number>;recent_tasks:Task[];recent_findings:Discovery[];activity:Activity[]}
const initial:OverviewData={tasks:{total:0,running:0,queued:0,completed:0,draft:0,failed:0,paused:0,cancelled:0},findings:0,confirmed:0,dynamic_tested:0,pending:0,simulated:0,knowledge:0,severity:{},recent_tasks:[],recent_findings:[],activity:[]}
const statuses:Record<string,string>={blocked:'执行结束 · 验证存在阻塞',waiting_user:'等待人工条件',needs_evidence:'等待补证',deleting:'删除未完成',running:'执行中',queued:'排队中',completed:'已完成',draft:'待启动',failed:'执行失败',paused:'已暂停',cancelled:'已取消'}
const severities:Record<string,string>={critical:'严重',high:'高危',medium:'中危',low:'低危',info:'信息'}
const count = (value: number) => (value || 0).toLocaleString('zh-CN')
const time=(value:string)=>value?beijingTime(value,'time'):'—'
export function ValidationBadge({status}:{status:string}){return <span className={`validation-tag validation-${status}`}><Icon name={status==='verified'?'shield':status==='performed'?'bolt':status==='simulated'?'code':'clock'} size={13}/>{validationLabels[status]||validationLabels.pending}</span>}

const issueDate = new Intl.DateTimeFormat('zh-CN', {
 timeZone: 'Asia/Shanghai', year: 'numeric', month: 'long', day: 'numeric', weekday: 'long',
})

// A static contour print. Sample the same height field for each isoline so
// neighboring ridges meet naturally. Draw once, independent of data refreshes.
function ContourPrint() {
 const canvas = useRef<HTMLCanvasElement>(null)
 useEffect(() => {
  if (!window.CanvasRenderingContext2D) return
  const ctx = canvas.current?.getContext('2d')
  if (!ctx) return
  const width = 600, height = 220, step = 5
  ctx.setTransform(2, 0, 0, 2, 0, 0)
  ctx.clearRect(0, 0, width, height)

  const columns = width / step + 1, rows = height / step + 1
  const samples = new Float32Array(rows * columns)
  for (let row = 0; row < rows; row++) {
   for (let col = 0; col < columns; col++) {
    const x = col * step / height, y = row * step / height
    const fold = y + 0.19 * Math.sin(3.5 * x - 0.7) + 0.09 * Math.sin(7.2 * x + y * 2)
    const ridge = Math.exp(-Math.pow((fold - 0.55) * 2.65, 2))
    const summit = 0.95 * Math.exp(-Math.pow((x - 1.37) * 1.55, 2)) + 0.58 * Math.exp(-Math.pow((x - 2.38) * 2.65, 2))
    samples[row * columns + col] = (0.22 + summit) * ridge + x * 0.16 + y * 0.05
   }
  }
  ctx.strokeStyle = '#504c3a'
  for (let level = 0; level < 56; level++) {
   const threshold = 0.04 + level * 0.025
   ctx.beginPath()
   for (let row = 0; row < rows - 1; row++) {
    for (let col = 0; col < columns - 1; col++) {
     const top = row * columns + col
     const a = samples[top], b = samples[top + 1], c = samples[top + columns + 1], d = samples[top + columns]
     const x = col * step, y = row * step
     const points: [number,number][] = []
     if ((a < threshold) !== (b < threshold)) points.push([x + step * (threshold-a)/(b-a), y])
     if ((b < threshold) !== (c < threshold)) points.push([x + step, y + step * (threshold-b)/(c-b)])
     if ((c < threshold) !== (d < threshold)) points.push([x + step * (threshold-d)/(c-d), y + step])
     if ((d < threshold) !== (a < threshold)) points.push([x, y + step * (threshold-a)/(d-a)])
     for (let i = 0; i + 1 < points.length; i += 2) {
      ctx.moveTo(...points[i])
      ctx.lineTo(...points[i + 1])
     }
    }
   }
   ctx.globalAlpha = level % 5 === 0 ? 0.7 : 0.46
   ctx.lineWidth = level % 5 === 0 ? 1.25 : 0.75
   ctx.stroke()
  }
 }, [])
 return <div className="folio-contours" aria-hidden="true"><canvas ref={canvas} width={1200} height={440}/></div>
}

function Sheet({title, children, action}: {title: string; children: ReactNode; action?: ReactNode}) {
 return <section className="folio-sheet">
  <header className="folio-sheet-head"><h2>{title}</h2>{action}</header>
  {children}
 </section>
}

export default function OverviewPage({onOpenTask,action,onQueue,onProject}:{onOpenTask:(id:string,pid:string)=>void;action:ReactNode;onQueue:()=>void;onProject:()=>void}) {
 const [data,setData] = useState(initial)
 const [error,setError] = useState('')
 const [filter,setFilter] = useState('all')
 const [synced,setSynced] = useState('')
 useEffect(() => {
  let active = true, inFlight = false
  async function load() {
   if (inFlight) return
   inFlight = true
   try {
    const value = await api<OverviewData>('/api/overview')
    if (active && typeof value.tasks?.total === 'number') {
     setData(value)
     setSynced(new Date().toISOString())
     setError('')
    }
   } catch (e) {
    if (active) setError((e as Error).message)
   } finally {
    inFlight = false
   }
  }
  void load()
  const timer = window.setInterval(load, 1800)
  return () => { active = false; clearInterval(timer) }
 }, [])

 const reading = !synced && !error
 const unavailable = !synced && !!error
 const {total=0,running=0,queued=0,completed=0} = data.tasks
 const metrics = [
  {label:'全部任务', value:total, note:`${count(completed)} 项已完成`},
  {label:'漏洞发现', value:data.findings, note:`${count(data.confirmed)} 项已确认`},
  {label:'已动态验证', value:data.dynamic_tested, note:`${count(data.pending)} 项待验证或受阻`},
  {label:'知识沉淀', value:data.knowledge, note:'全局知识条目'},
 ]
 const segments = [
  {key:'completed', label:'已完成', value:completed},
  {key:'running', label:'执行中', value:running},
  {key:'queued', label:'排队中', value:queued},
  {key:'other', label:'其他状态', value:Math.max(0,total-running-queued-completed)},
 ]
 const rows = data.recent_findings.filter(f => filter === 'all'
  || filter === 'dynamic' && ['performed','verified','not_reproduced'].includes(f.dynamic_status)
  || filter === 'pending' && ['pending','blocked'].includes(f.dynamic_status)
  || filter === 'simulation' && f.dynamic_status === 'simulated')
 return <div className="overview-folio">
  {error && <IntegrationError>{error}</IntegrationError>}
  <header className="folio-masthead">
   <ContourPrint/>
   <div className="folio-lead">
    <time className="folio-date" dateTime={synced || undefined}>{issueDate.format(synced ? new Date(synced) : new Date())}</time>
    <h1>工作总览</h1>
    <p>{synced ? `执行中 ${count(running)} 项，排队中 ${count(queued)} 项。` : error ? '工作区数据暂不可用。' : '正在同步工作区记录…'}</p>
    <div className="folio-lead-actions">{action}<button type="button" className="folio-text-button" onClick={onQueue}>查看执行队列 <Icon name="arrow" size={15}/></button></div>
   </div>
   {synced && <span className="folio-sync"><i/>更新于 <time dateTime={synced}>{time(synced)}</time></span>}
  </header>

  <div className="folio-metrics">{metrics.map(metric =>
   <section className="folio-metric" role="group" aria-label={metric.label} key={metric.label}>
    <h2>{metric.label}</h2>
    <strong>{synced ? count(metric.value) : '—'}</strong>
    <span>{synced ? metric.note : '等待数据'}</span>
   </section>
  )}</div>

  <div className="folio-columns">
   <div className="folio-primary">
    <Sheet title="最近任务">
     {data.recent_tasks.length > 0
      ? <div className="folio-task-list">{data.recent_tasks.map(task => <button className="folio-task" key={task.id} onClick={()=>onOpenTask(task.id,task.project_id)}>
       <strong>{task.name}</strong>
       <small>{task.module==='reverse'?'客户端':task.module==='both'?'双方向':'服务端'} · {task.mode==='native'?'真实执行':'模拟演示'}</small>
       <span className="folio-state">{statuses[taskDisplayStatus(task)]||task.status}</span>
       <Icon name="arrow" size={15}/>
      </button>)}</div>
      : <div className="folio-empty"><Icon name="folder" size={22}/><div><strong>{unavailable ? '任务记录暂不可用' : reading ? '正在读取任务记录…' : '暂无任务记录'}</strong>{synced && <p>创建项目后可添加样本和审查任务。</p>}</div></div>}
     <div className="folio-actions"><button type="button" className="folio-text-button" onClick={onProject}><Icon name="plus" size={15}/> 创建项目</button></div>
    </Sheet>
    <Sheet title="漏洞与候选发现" action={<select aria-label="验证状态筛选" value={filter} onChange={event=>setFilter(event.target.value)}><option value="all">全部记录</option><option value="dynamic">已动态验证</option><option value="pending">待验证 / 受阻</option><option value="simulation">模拟发现</option></select>}>
     {rows.length ? <div className="folio-finding-list" tabIndex={0} role="region" aria-label="发现列表">{rows.map(f => <article className="folio-finding" key={`${f.task_id}/${f.id}`}>
      <div className="folio-finding-meta"><span className={`severity severity-${f.severity}`}>{severities[f.severity]||f.severity}</span><ValidationBadge status={f.dynamic_status}/></div>
      <button type="button" className="folio-title-link" onClick={()=>onOpenTask(f.task_id,f.project_id)}>{f.title}</button>
      <p className="folio-source">{f.project_name||'来源项目已删除'} / {f.task_name}</p>
      <ExpandableText value={f.dynamic_validation?.detail||f.description||'尚无影响说明'} label="完整影响说明"/>
     </article>)}</div>
      : <div className="folio-empty"><Icon name="file" size={22}/><div><strong>{unavailable ? '发现记录暂不可用' : reading ? '正在读取发现记录…' : filter==='all'?'暂无发现记录':'当前筛选无记录'}</strong>{synced && <p>{filter==='all'?'已登记的问题会在此保留验证状态与来源。':'可切换验证状态查看其他记录。'}</p>}</div></div>}
     {data.simulated > 0 && <p className="folio-note">另有 {data.simulated} 条模拟发现，单独统计。</p>}
    </Sheet>
   </div>
   <aside className="folio-secondary" aria-label="任务与风险统计">
    <Sheet title="任务状态分布">
     <div className="folio-track" role="img" aria-label={segments.map(s=>`${s.label} ${s.value} 项`).join('，')}>
      {segments.map(s => <span key={s.key} className={`folio-segment segment-${s.key}`} style={{width:`${total ? s.value/total*100 : 0}%`}}/>)}
     </div>
     <dl className="folio-states">{segments.map(s=><div key={s.key}><dt><i className={`folio-segment segment-${s.key}`}/>{s.label}</dt><dd>{synced ? count(s.value) : '—'}</dd></div>)}</dl>
    </Sheet>
    <Sheet title="风险与验证">
     <dl className="folio-risk">{['critical','high','medium','low'].map(level=><div key={level}><dt>{severities[level]}</dt><dd><span><i className={`folio-risk-${level}`} style={{width:`${data.findings?(data.severity[level]||0)/data.findings*100:0}%`}}/></span><b>{synced ? count(data.severity[level]) : '—'}</b></dd></div>)}</dl>
    </Sheet>
    <Sheet title="最近操作">
     {data.activity.length ? <ol className="folio-activity">{data.activity.slice(0,6).map(event=><li key={event.id}><time dateTime={event.created_at}>{time(event.created_at)}</time><span>{event.message}</span></li>)}</ol> : <p className="folio-muted">{unavailable ? '操作记录暂不可用' : reading ? '正在读取操作记录…' : '暂无操作记录'}</p>}
    </Sheet>
   </aside>
  </div>
  <TokenUsageSummary usage={data.token_usage} scope="累计"/>
 </div>
}
