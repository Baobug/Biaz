import {useEffect,useState} from 'react'
import {api} from './api'
import {Icon} from './Icon'
import {beijingTime} from './time'
import NativeSessions from './NativeSessions'
import {HistoryDisclosure,HistoryFilters,HistoryHeading,HistoryPager,HistoryStatus} from './ExecutionHistoryUI'
import {activePhases,elapsed,matchesHistoryFilter,moduleName,needsAttention,runSummary,timeValue,type HistoryFilter} from './executionHistory'

type GuardReview={id:string;role:string;module:string;status:string;audit_entries:number;total_entries:number;truncated:boolean;result?:{violations:{kind:string;severity:string;summary:string;evidence:string;residual_risk:string;recommendation:string}[];notes:string[]};error?:string;created_at:string}
type ModelDiagnostic={response_id:string;operation:string;phase:string;code:string;http_status?:number;provider_code?:string;message:string;retryable:boolean;attempt:number;time:string}
type InitialBudget={context_window:number;output_reserve:number;default_context_window:boolean;default_output_reserve:boolean}
type Attempt={model?:string;initial_budget?:InitialBudget;model_diagnosis?:string;model_diagnostics?:ModelDiagnostic[];id:string;module:string;status:string;agent_id?:string;agent_name?:string;thread_id?:string;output?:string;error?:string;created_at:string;updated_at:string}
const PAGE_SIZE=10

function RunDetails({run}:{run:Attempt}){
 const summary=runSummary(run.output)
 const budget=run.initial_budget
 const diagnosis=run.model_diagnosis||(run.error==='recent context exceeds input budget'?'近期消息超过本地输入预算。这条历史记录未保存预算分项。':undefined)
 return <div className="history-run-body">
  {summary&&<div className="history-run-summary"><span className="history-eyebrow">执行摘要</span><p>{summary}</p></div>}
  {(diagnosis||run.error)&&<div className="history-notice history-notice-issue"><Icon name="info" size={16}/><p>{diagnosis||run.error}</p></div>}
  <div className="history-detail-disclosures">
   <HistoryDisclosure title="完整执行输出"><pre className="history-raw-output">{run.output||'等待执行器输出。'}</pre></HistoryDisclosure>
   {(run.model_diagnostics||[]).length>0&&<HistoryDisclosure title="模型通道诊断" meta={`${run.model_diagnostics!.length} 条（含子线程）`}><ul className="history-diagnostics">{run.model_diagnostics!.map((d,i)=><li key={`${d.response_id}-${d.attempt}-${i}`}><strong>{d.message}</strong><p>{d.operation} / {d.phase} · {d.code} · 尝试 {d.attempt}/3 · {d.retryable?'可恢复 HTTP 错误':'未自动重试此类错误'}</p><small>{beijingTime(d.time)} · {d.response_id}</small></li>)}</ul></HistoryDisclosure>}
   {diagnosis&&run.error&&<HistoryDisclosure title="原始错误记录"><pre className="history-raw-output">{run.error}</pre></HistoryDisclosure>}
   <HistoryDisclosure title="执行信息"><dl className="history-metadata">
    <dt>记录</dt><dd>{run.id}</dd><dt>线程</dt><dd>{run.thread_id||'尚未创建'}</dd><dt>执行角色</dt><dd>{run.agent_name||run.agent_id||'—'}</dd>
    {run.model&&<><dt>模型</dt><dd>{run.model}</dd></>}
    {budget&&<>
     <dt>初始上下文窗口</dt><dd>{budget.context_window.toLocaleString('zh-CN')} tokens · {budget.default_context_window?'宿主默认':'任务配置'}</dd>
     <dt>初始输出预留</dt><dd>{budget.output_reserve.toLocaleString('zh-CN')} tokens · {budget.default_output_reserve?'宿主默认':'任务配置'}</dd>
    </>}
    <dt>开始时间</dt><dd>{beijingTime(run.created_at)}</dd><dt>更新时间</dt><dd>{beijingTime(run.updated_at)}</dd>
   </dl></HistoryDisclosure>
  </div>
 </div>
}
function RunRow({run,number}:{run:Attempt;number:number}){
 const [open,setOpen]=useState(false)
 const duration=elapsed(run.created_at,activePhases.has(run.status)?new Date().toISOString():run.updated_at)
 return <details className="history-run" open={open}><summary onClick={e=>{e.preventDefault();setOpen(!open)}}>
  <span className="history-row-icon"><Icon name={run.module==='reverse'?'phone':run.module==='validation'?'shield':'code'} size={17}/></span>
  <div className="history-run-copy"><strong>{moduleName(run.module)}模块{run.agent_name?` · ${run.agent_name}`:''}</strong><span className="history-row-meta"><span>第 {number} 次</span><time dateTime={run.created_at}>{beijingTime(run.created_at)}</time>{duration&&<span>{activePhases.has(run.status)?'已进行':'历时'} {duration}</span>}{(run.error||run.model_diagnosis)&&<span className="history-inline-issue">有错误诊断</span>}</span></div>
  <HistoryStatus status={run.status}/><Icon name="chevron" size={15} className="history-row-chevron"/>
 </summary>{open&&<RunDetails run={run}/>}</details>
}
export default function RuntimeRuns({projectId,taskId}:{projectId:string;taskId:string}){
 const [runs,setRuns]=useState<Attempt[]>([]),[reviews,setReviews]=useState<GuardReview[]>([]),[error,setError]=useState(''),[auditError,setAuditError]=useState(''),[loading,setLoading]=useState(true)
 const [filter,setFilter]=useState<HistoryFilter>('all'),[module,setModule]=useState('all'),[page,setPage]=useState(1)
 useEffect(()=>{
  let alive=true,inFlight=false
  setRuns([]);setReviews([]);setError('');setAuditError('');setLoading(true);setFilter('all');setModule('all');setPage(1)
  async function load(){
   if(inFlight)return;inFlight=true
   try{
    const query=new URLSearchParams({project_id:projectId,task_id:taskId})
    const values=await Promise.allSettled([api<Attempt[]>(`/api/runtime/runs?${query}`),api<GuardReview[]>(`/api/runtime/guard-reviews?${query}`)])
    if(!alive)return
    if(values[0].status==='fulfilled'){setRuns(Array.isArray(values[0].value)?values[0].value.filter(r=>r&&typeof r.id==='string'&&typeof r.module==='string'&&typeof r.status==='string'):[]);setError('')}else setError((values[0].reason as Error).message)
    if(values[1].status==='fulfilled'){setReviews(Array.isArray(values[1].value)?values[1].value.filter(r=>r&&r.role==='guard-auditor'):[]);setAuditError('')}else setAuditError('隔离审计记录暂不可用。')
    setLoading(false)
   }finally{inFlight=false}
  }
  void load();const timer=setInterval(()=>void load(),2000)
  return()=>{alive=false;clearInterval(timer)}
 },[projectId,taskId])
 const inModule=runs.filter(r=>module==='all'||r.module===module)
 const counts={all:inModule.length,active:inModule.filter(r=>activePhases.has(r.status)).length,attention:inModule.filter(r=>needsAttention(r.status)).length}
 const sorted=[...runs].sort((a,b)=>timeValue(b.created_at)-timeValue(a.created_at)||a.id.localeCompare(b.id))
 const numbers=new Map([...sorted].reverse().map((run,index)=>[run.id,index+1]))
 const visible=sorted.filter(r=>(module==='all'||r.module===module)&&matchesHistoryFilter(r.status,filter))
 const pages=Math.max(1,Math.ceil(visible.length/PAGE_SIZE)),currentPage=Math.min(page,pages)
 const modules=[...new Set(runs.map(r=>r.module))]
 return <section className="panel execution-history" aria-label="BaizAgent 执行历史">
  <header className="history-panel-heading"><div><h2>执行历史</h2><p>会话进度、模块结果与审计记录</p></div><span className="history-sync"><Icon name="refresh" size={13}/>自动更新</span></header>
  <NativeSessions key={taskId} taskId={taskId}/>
  <section className="history-section history-runs" aria-label="模块执行记录">
   <HistoryHeading icon="code" title="模块执行记录" description="按时间倒序，展开查看摘要与完整结果。" count={`${runs.length} 次`}/>
   {error&&<p role="alert" className="history-notice history-notice-issue">{error}</p>}
   {!!runs.length&&<div className="history-toolbar"><HistoryFilters value={filter} onChange={v=>{setFilter(v);setPage(1)}} counts={counts} label="模块状态筛选"/>{modules.length>1&&<label className="history-select"><span className="sr-only">执行模块筛选</span><select value={module} onChange={e=>{setModule(e.target.value);setPage(1)}}><option value="all">全部模块</option>{modules.map(m=><option value={m} key={m}>{moduleName(m)}</option>)}</select></label>}</div>}
   <div className="history-run-list">{visible.slice((currentPage-1)*PAGE_SIZE,currentPage*PAGE_SIZE).map(run=><RunRow key={`${taskId}/${run.id}`} run={run} number={numbers.get(run.id)!}/>)}
    {loading?<p className="history-empty" role="status">正在读取执行记录…</p>:!visible.length&&<p className="history-empty">{runs.length?'当前筛选下没有执行记录。':'尚无执行记录。启动任务后会在这里保存每轮结果。'}</p>}
   </div>
   <HistoryPager page={currentPage} pages={pages} total={visible.length} onChange={setPage} label="模块记录分页"/>
  </section>
  {(reviews.length>0||auditError)&&<section className="history-section history-audits" aria-label="隔离护栏审计"><HistoryDisclosure title="护栏审计子 Agent · 隔离只读" meta={`${reviews.length} 条审计`}><p className="history-audit-hint">审计建议仅用于风险控制，不构成漏洞验证。</p>{auditError&&<p role="alert" className="history-notice history-notice-issue">{auditError}</p>}{[...reviews].sort((a,b)=>timeValue(b.created_at)-timeValue(a.created_at)).map(review=><HistoryDisclosure key={review.id} title={`${moduleName(review.module)} · 审计覆盖 ${review.audit_entries}/${review.total_entries}`} meta={review.truncated?'部分记录':beijingTime(review.created_at)} className="history-audit-row"><HistoryStatus status={review.status}/>{review.error&&<p className="history-notice history-notice-issue">{review.error}</p>}{review.result&&<pre className="history-raw-output">{JSON.stringify(review.result,null,2)}</pre>}</HistoryDisclosure>)}</HistoryDisclosure></section>}
 </section>
}
