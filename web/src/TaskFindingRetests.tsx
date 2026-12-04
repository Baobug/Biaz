import {useEffect,useState} from 'react'
import {api} from './api'
import type {Task} from './types'
type Retest={id:string;finding_id:string;retest_task_id:string;status:string;conclusion?:{verdict:string;summary:string};error?:string}
const labels:Record<string,string>={queued:'已排队',running:'复测中',completed:'已完成',interrupted:'已中断',cancelled:'已取消',paused:'已暂停',reproduced:'仍可复现',fixed:'已修复',inconclusive:'无法确认'}
export default function TaskFindingRetests({task}:{task:Task}){
 const [jobs,setJobs]=useState<Retest[]>([]),[busy,setBusy]=useState(''),[error,setError]=useState('')
 useEffect(()=>{let alive=true;setJobs([]);const load=()=>api<Retest[]>(`/api/tasks/${encodeURIComponent(task.id)}/retests`).then(v=>{if(alive)setJobs(Array.isArray(v)?v:[])}).catch(e=>{if(alive)setError((e as Error).message)});void load();const timer=setInterval(load,2500);return()=>{alive=false;clearInterval(timer)}},[task.id])
 const findings=task.findings.filter(f=>f.verdict==='verified_dynamic'&&f.dynamic_validation?.status==='verified')
 async function start(id:string){setBusy(id);setError('');try{const job=await api<Retest>(`/api/tasks/${encodeURIComponent(task.id)}/findings/${encodeURIComponent(id)}/retests`,{request_id:crypto.randomUUID(),instructions:''});setJobs(old=>[...old,job])}catch(e){setError((e as Error).message)}finally{setBusy('')}}
 return <section className="finding-retests" aria-label="独立漏洞复测"><h3>独立漏洞复测</h3><p className="muted">仅复测选定漏洞，使用独立任务和新证据。原漏洞与历史报告保留。</p>{error&&<p role="alert">{error}</p>}{findings.map(f=><div className="finding-retest-row" key={f.id}><span>{f.title}</span><button className="button" disabled={!!busy||jobs.some(j=>j.finding_id===f.id&&['running','queued','paused'].includes(j.status))} onClick={()=>void start(f.id)}>{busy===f.id?'正在创建…':'发起复测'}</button></div>)}{jobs.map(j=><div key={j.id} className="finding-retest-row"><span>{labels[j.conclusion?.verdict||j.status]||j.status}{j.conclusion?.summary&&` · ${j.conclusion.summary}`}{j.error&&` · ${j.error}`}</span><a className="button" href={`/?project=${encodeURIComponent(task.project_id)}&task=${encodeURIComponent(j.retest_task_id)}#tasks/${encodeURIComponent(j.retest_task_id)}`}>打开复测任务</a></div>)}</section>
}
