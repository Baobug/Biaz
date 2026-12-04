import {conciseTaskTitle} from './validationPresentation'
import {useEffect,useState} from 'react'
import {beijingTime} from './time'
import {Icon} from './Icon'
import {CardBadge,CardHeader,CardDetails} from './WorkbenchCards'
import {api} from './api'
type Entry={id:string;key:string;kind:string;title:string;body:string;status:string;version:number;run_id:string;thread_id?:string;owner?:string;lease_until?:string;evidence_ids:string[];hypothesis?:{entry:{description:string};gate:{description:string};bridge:{description:string};sink:{description:string};requires_login:boolean}}
const labels:Record<string,string>={open:'待处理',needs_evidence:'待补证',claimed:'已领取',resolved:'已收口',rejected:'已排除'}
const kinds:Record<string,string>={observation:'实际观察',question:'待解问题',decision:'分析决策',checkpoint:'进度检查点',hypothesis:'验证方案'}
export default function TaskBlackboard({taskId,running}:{taskId:string;running:boolean}){
 const [entries,setEntries]=useState<Entry[]>([]),[error,setError]=useState(false),[loading,setLoading]=useState(true)
 const [query,setQuery]=useState(''),[status,setStatus]=useState('all'),[page,setPage]=useState(1)
 useEffect(()=>{let active=true;setEntries([]);setError(false);setLoading(true);setQuery('');setStatus('all');setPage(1)
  const load=async()=>{try{const value=await api<{entries:Entry[]}>(`/api/tasks/${encodeURIComponent(taskId)}/blackboard`);if(!Array.isArray(value.entries))throw new Error('invalid blackboard response');if(active){setEntries(value.entries);setError(false)}}catch{if(active)setError(true)}finally{if(active)setLoading(false)}}
  void load();const timer=running?setInterval(()=>void load(),5000):undefined;return()=>{active=false;if(timer)clearInterval(timer)}
 },[taskId,running])
 const visible=entries.filter(e=>(status==='all'||e.status===status)&&[e.title,e.body,e.key,e.run_id,e.thread_id,JSON.stringify(e.hypothesis||{})].join(' ').toLowerCase().includes(query.toLowerCase()))
 const pages=Math.max(1,Math.ceil(visible.length/24)),current=Math.min(page,pages)
 return <section className="task-blackboard workbench-board" aria-label="共享黑板" aria-busy={loading}>
  <header className="workbench-section-heading"><div><h2>共享黑板</h2><p>主、子 Agent 的观察与待办，按状态查看；已收口不代表漏洞成立。</p></div><CardBadge>{entries.length} 条记录</CardBadge></header>
  {!!entries.length&&<><div className="workbench-filters" role="group" aria-label="黑板状态筛选">{[['all','全部'],...Object.entries(labels)].filter(([id])=>id==='all'||id===status||entries.some(e=>e.status===id)).map(([id,label])=><button type="button" key={id} aria-pressed={status===id} onClick={()=>{setStatus(id);setPage(1)}}>{label}<span>{id==='all'?entries.length:entries.filter(e=>e.status===id).length}</span></button>)}</div><div className="workbench-search-row"><div className="search-input"><Icon name="search" size={17}/><input aria-label="搜索黑板" placeholder="搜索标题、正文、线索或来源" value={query} onChange={e=>{setQuery(e.target.value);setPage(1)}}/></div><span className="field-hint">{visible.length} 条匹配</span></div></>}
  {error&&<p className="field-error" role="status">黑板暂时无法读取，保留上次结果。</p>}
  {!entries.length?<div className="workbench-empty"><Icon name="file" size={25}/>{loading?'正在读取共享条目…':error?'请稍后重新打开黑板。':'暂无共享条目，Agent 可通过黑板工具发布和领取问题。'}</div>:!visible.length?<div className="workbench-empty">没有匹配的共享条目。</div>:<div className="workbench-grid blackboard-card-grid">{visible.slice((current-1)*24,current*24).map(e=><article className="workbench-card blackboard-card" key={e.id} aria-label={conciseTaskTitle(e.title,kinds[e.hypothesis?'hypothesis':e.kind]||'共享记录')}>
   <CardHeader icon={e.hypothesis?'route':e.kind==='question'?'info':'file'} title={conciseTaskTitle(e.title,kinds[e.hypothesis?'hypothesis':e.kind]||'共享记录')} description={conciseTaskTitle(e.title,'')?(kinds[e.hypothesis?'hypothesis':e.kind]||e.kind):undefined} badge={<CardBadge tone={e.status}>{labels[e.status]||e.status}</CardBadge>}/>
   <p className="workbench-card-summary card-preview">{e.body||'暂无正文'}</p>
   <div className="workbench-card-meta"><span><Icon name="route" size={13}/>{e.owner?'领取记录':'共享条目'}</span><span>版本 {e.version}</span>{!!e.evidence_ids?.length&&<span>{e.evidence_ids.length} 条证据引用</span>}</div>
   <CardDetails label="查看完整条目"><p className="field-hint">原始标题：{e.title}</p><p><code>{e.key}</code></p><pre>{e.body}</pre><p className="field-hint">来源：{e.thread_id||e.run_id}{e.owner&&` · 领取者：${e.owner} · 租期至 ${beijingTime(e.lease_until,'full')}`}</p>{e.hypothesis&&<dl className="blackboard-hypothesis">{(['entry','gate','bridge','sink'] as const).map(k=><div key={k}><dt>{{entry:'入口',gate:'门禁',bridge:'桥能力',sink:'影响点'}[k]}</dt><dd>{e.hypothesis![k].description}</dd></div>)}</dl>}{!!e.evidence_ids?.length&&<p className="field-hint">证据：{e.evidence_ids.join('、')}</p>}</CardDetails>
  </article>)}</div>}
  {pages>1&&<nav className="workbench-pagination" aria-label="黑板分页"><span>第 {current} / {pages} 页</span><div><button className="button" disabled={current===1} onClick={()=>setPage(current-1)}>上一页</button><button className="button" disabled={current===pages} onClick={()=>setPage(current+1)}>下一页</button></div></nav>}
 </section>
}
