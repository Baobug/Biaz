import {useEffect,useState} from 'react'
import {api} from './api'
import {Icon} from './Icon'
import {CardBadge,CardDetails} from './WorkbenchCards'

type Job={id:string;tool?:string;class?:string;classes?:string[];status:string;lane?:string;created_at?:string;wait_ms?:number;elapsed_ms?:number;progress?:number;progress_total?:number;cache_hit?:boolean;cache_scope?:string;error_kind?:string;error?:string;output_directory:string;log_file:string}
type Fact={sample_id:string;package:string;version_name?:string;version_code?:string}
const states:Record<string,string>={queued:'排队',running:'执行中',completed:'完成',partial:'部分产物',failed:'失败',cancelled:'已取消',interrupted:'已中断'}
const duration=(ms=0)=>ms<1000?'<1秒':ms<60000?`${Math.round(ms/1000)}秒`:`${Math.floor(ms/60000)}分${Math.round(ms%60000/1000)}秒`
export default function TaskReverseJobs({taskId,running}:{taskId:string;running:boolean}){
 const [facts,setFacts]=useState<Fact[]>([]),[jobs,setJobs]=useState<Job[]>([]),[unavailable,setUnavailable]=useState(false),[limit,setLimit]=useState(6),[expanded,setExpanded]=useState(false)
 useEffect(()=>setExpanded(false),[taskId])
 useEffect(()=>{let active=true;setJobs([]);setFacts([]);setUnavailable(false);setLimit(6)
  const load=async()=>{try{const data=await api<{jobs:Job[];sample_facts?:Fact[]}>(`/api/tasks/${encodeURIComponent(taskId)}/reverse-jobs`);if(!Array.isArray(data.jobs))throw new Error('invalid job response');if(active){setJobs(data.jobs);setFacts(data.sample_facts||[]);setUnavailable(false)}}catch{if(active)setUnavailable(true)}}
  void load();const timer=running?setInterval(()=>void load(),5000):undefined
  return()=>{active=false;if(timer)clearInterval(timer)}
 },[taskId,running])
 if(!jobs.length)return unavailable?<section className="task-reverse-jobs" aria-label="离线工具作业"><div className="offline-jobs-summary"><h3>离线工具作业</h3><span role="status" className="offline-jobs-warning">状态暂不可用</span></div></section>:null
 const active=jobs.filter(j=>j.status==='running').length,queued=jobs.filter(j=>j.status==='queued').length
 const issues=jobs.filter(j=>j.error||['failed','partial','interrupted'].includes(j.status)).length
 return <section className="task-reverse-jobs" aria-label="离线工具作业">
  <details className="offline-jobs-disclosure" open={expanded} onToggle={e=>setExpanded(e.currentTarget.open)}>
   <summary className="offline-jobs-summary"><h3>离线工具作业</h3><span>{jobs.length} 项作业{active?` · ${active} 项执行中`:''}{queued?` · ${queued} 项排队`:''}</span>{(issues>0||unavailable)&&<span className="offline-jobs-warning">{issues?`${issues} 项异常`:''}{issues&&unavailable?' · ':''}{unavailable?'刷新失败':''}</span>}<Icon name="chevron" size={14}/></summary>
   {expanded&&<div className="offline-jobs-body">
  {unavailable&&<p role="status" className="field-error">状态刷新失败，以下为上次读取结果。</p>}
  <ul className="offline-job-list" aria-label="离线作业列表">{jobs.slice(0,limit).map(job=><li className="offline-job-row" key={job.id}>
   <div className="offline-job-heading"><h4>{job.tool||'jadx'}</h4><span>{job.class||(job.classes?.length?`${job.classes.length} 个类`:job.tool==='jadx'?'全量反编译':'样本索引 / 检查')}</span><CardBadge tone={job.status==='completed'?'ready':job.status==='failed'?'issue':['queued','running','partial'].includes(job.status)?'pending':'neutral'}>{states[job.status]||job.status}</CardBadge></div>
   <div className="offline-job-meta"><span>{job.lane==='light'?'轻量作业':'重型作业'}</span>{job.cache_hit&&<span><Icon name="check" size={13}/>{job.cache_scope==='sample'?'样本缓存':'任务内复用'}</span>}<span>排队 {job.created_at?duration(job.wait_ms):'未记录'}</span><span>运行 {job.created_at?duration(job.elapsed_ms):'未记录'}</span></div>
   {!!job.progress_total&&<div className="offline-job-progress"><progress aria-label={`${job.tool||'jadx'} 作业进度`} value={Math.max(0,Math.min(job.progress||0,job.progress_total))} max={job.progress_total}/><span>{job.progress||0}/{job.progress_total} ({Math.floor((job.progress||0)*100/job.progress_total)}%)</span></div>}
   {job.error&&<p className="offline-job-error">{job.error_kind==='oom'?'内存不足：':job.error_kind==='timeout'?'超时：':''}{job.error}</p>}
   <CardDetails label="查看输出与日志"><p>产物：<code>{job.output_directory}</code></p><p>日志：<code>{job.log_file}</code></p>{facts.map(f=><p className="field-hint" key={f.sample_id}>样本 Manifest：<code>{f.package}</code> · {f.version_name||'未知'} · versionCode {f.version_code||'未知'}；设备运行版本须另行核对。</p>)}<p className="field-hint">部分产物保留供定向补充；作业完成不代表源码无误或漏洞成立。</p></CardDetails>
  </li>)}</ul>
  {jobs.length>limit&&<button className="button offline-job-more" onClick={()=>setLimit(limit+6)}>再显示 {Math.min(6,jobs.length-limit)} 项作业</button>}
   </div>}
  </details>
 </section>
}
