import {useCallback,useEffect,useRef,useState,type DragEvent,type PointerEvent} from 'react'
import {api} from './api'
import {Icon} from './Icon'
import {ActionButton,IntegrationEmpty,IntegrationError,IntegrationHeading} from './IntegrationUI'
import {ExpandableText} from './UIDisclosure'
import {beijingTime} from './time'
import {emptyQueue,moduleName,moveQueueTasks,queueDeviceConflict,queueStages,type QueueDrop,type QueueEntry,type QueueState} from './queueBoard'
import './queue-plans.css'
export type {QueueEntry,QueueState} from './queueBoard'

type Dragging={ids:string[];revision:number}
const stateNames:Record<string,string>={running:'执行中',queued:'等待执行',available:'未排队',draft:'未启动',paused:'已暂停',failed:'执行失败',cancelled:'已取消',waiting_device:'等待设备',waiting_user:'等待人工条件',needs_evidence:'等待补证',interrupted:'已中断'}
const targetKey=(target:QueueDrop|null)=>target?target.kind==='shelf'?'shelf':target.kind==='insert'?`insert:${target.index}`:`merge:${target.taskId}`:''

export default function QueuePage({onOpenTask}:{onOpenTask:(entry:QueueEntry)=>void}){
 const [queue,setQueue]=useState<QueueState>(emptyQueue),[loadError,setLoadError]=useState(''),[error,setError]=useState('')
 const [busy,setBusy]=useState(false),[loading,setLoading]=useState(true),[selectedId,setSelectedId]=useState(''),[mergeId,setMergeId]=useState('')
 const [dragging,setDragging]=useState<Dragging|null>(null),[hover,setHover]=useState<QueueDrop|null>(null),[notice,setNotice]=useState('')
 const alive=useRef(false),inFlight=useRef(false),mutation=useRef(false),epoch=useRef(0),drag=useRef<Dragging|null>(null),hoverRef=useRef<QueueDrop|null>(null),detail=useRef<HTMLElement>(null)
 const load=useCallback(async()=>{
  if(inFlight.current)return
  inFlight.current=true;const version=epoch.current
  try{const result=await api<QueueState>('/api/queue/tasks');if(alive.current&&!drag.current&&version===epoch.current){setQueue(result);setLoadError('')}}
  catch(reason){if(alive.current&&version===epoch.current)setLoadError((reason as Error).message)}
  finally{inFlight.current=false;if(alive.current)setLoading(false)}
 },[])
 useEffect(()=>{alive.current=true;void load();const timer=setInterval(()=>void load(),1800);return()=>{alive.current=false;clearInterval(timer)}},[load])
 const all=[...queue.running,...queue.waiting,...queue.available],byId=new Map(all.map(entry=>[entry.task_id,entry]))
 const stages=queueStages(queue.waiting),runningStages=queueStages(queue.running)
 const selected=byId.get(selectedId)||all[0]
 const supported=!!queue.layout_supported
 const movable=(entry:QueueEntry)=>supported&&!entry.execution_active&&!queue.running.some(item=>item.task_id===entry.task_id)&&(queue.waiting.some(item=>item.task_id===entry.task_id)||!entry.modules.some(module=>['waiting_device','waiting_user'].includes(module.status)))
 const eligible=all.filter(movable)
 const chosenStage=selected?stages.findIndex(stage=>stage.includes(selected.task_id)):-1
 const chosenParallel=chosenStage>=0&&stages[chosenStage].length>1
 const queuedDrag=!!dragging?.ids.some(id=>queue.waiting.some(entry=>entry.task_id===id))
 function hasQueuedSource(){return !!drag.current?.ids.some(id=>queue.waiting.some(entry=>entry.task_id===id))}

 async function perform(path:string,body:unknown,method='POST',message=''){
  if(mutation.current)return
  mutation.current=true;epoch.current++;setBusy(true);setError('');setNotice('')
  try{const result=await api<QueueState>(path,body,method);if(alive.current){setQueue(result);setNotice(message)}}
  catch(reason){if(alive.current)setError((reason as Error).message);await load()}
  finally{mutation.current=false;if(alive.current)setBusy(false)}
 }
 function updateHover(target:QueueDrop|null){if(targetKey(hoverRef.current)===targetKey(target))return;hoverRef.current=target;setHover(target)}
 function end(){drag.current=null;setDragging(null);updateHover(null)}
 function begin(ids:string[]){if(busy||!supported)return;const value={ids,revision:queue.revision};drag.current=value;setDragging(value);setNotice('')}
 async function saveDrop(ids:string[],target:QueueDrop,revision=queue.revision){
  if(busy||!supported)return
  if(target.kind==='shelf'){
   const queued=ids.filter(id=>queue.waiting.some(entry=>entry.task_id===id))
   if(!queued.length)return
   setSelectedId(queued[0]);setMergeId('')
   await perform('/api/queue/tasks/dequeue',{revision,task_ids:queued},'POST','已移回未排队，进度和材料保留。')
   return
  }
  const next=moveQueueTasks(stages,ids,target)
  if(JSON.stringify(next)===JSON.stringify(stages))return
  const conflict=queueDeviceConflict(next,byId)
  if(conflict){setError(conflict);setNotice('');return}
  setSelectedId(ids[0]);setMergeId('')
  await perform('/api/queue/tasks/layout',{revision,stages:next},'PUT','编排已保存，点击“开始执行”派发后续任务。')
 }
 function drop(target:QueueDrop){const source=drag.current;end();if(source)void saveDrop(source.ids,target,source.revision)}
 function select(entry:QueueEntry){
  setSelectedId(entry.task_id);setMergeId('')
  if(window.matchMedia?.('(max-width: 900px)').matches)requestAnimationFrame(()=>detail.current?.scrollIntoView?.({block:'start',behavior:window.matchMedia('(prefers-reduced-motion: reduce)').matches?'instant':'smooth'}))
 }
 function cardTarget(event:DragEvent<HTMLElement>,entry:QueueEntry,index?:number):QueueDrop{
  if(hasQueuedSource()&&event.currentTarget.closest('[data-drop-shelf]'))return{kind:'shelf'}
  const rect=event.currentTarget.getBoundingClientRect(),edge=Math.min(18,rect.height/4)
  if(index!==undefined&&rect.height>0){if(event.clientY<rect.top+edge)return{kind:'insert',index};if(event.clientY>rect.bottom-edge)return{kind:'insert',index:index+1}}
  return{kind:'merge',taskId:entry.task_id}
 }
 function pointerTarget(x:number,y:number):QueueDrop|null{
  const element=document.elementFromPoint(x,y),shelf=element?.closest<HTMLElement>('[data-drop-shelf]'),insert=element?.closest<HTMLElement>('[data-drop-insert]')
  if(shelf&&hasQueuedSource())return{kind:'shelf'}
  if(insert)return{kind:'insert',index:Number(insert.dataset.dropInsert)}
  const card=element?.closest<HTMLElement>('[data-drop-task]'),id=card?.dataset.dropTask,entry=id?byId.get(id):undefined
  if(!card||!id||!entry||!movable(entry))return null
  const index=stages.findIndex(stage=>stage.includes(id)),rect=card.getBoundingClientRect(),edge=Math.min(18,rect.height/4)
  if(index>=0&&y<rect.top+edge)return{kind:'insert',index}
  if(index>=0&&y>rect.bottom-edge)return{kind:'insert',index:index+1}
  return{kind:'merge',taskId:id}
 }
 function touchStart(event:PointerEvent<HTMLButtonElement>,ids:string[]){if(event.pointerType==='mouse'||busy)return;event.preventDefault();begin(ids);event.currentTarget.setPointerCapture?.(event.pointerId)}
 function touchMove(event:PointerEvent<HTMLButtonElement>){if(event.pointerType==='mouse'||!drag.current)return;updateHover(pointerTarget(event.clientX,event.clientY))}
 function touchEnd(event:PointerEvent<HTMLButtonElement>){if(event.pointerType==='mouse'||!drag.current)return;const target=pointerTarget(event.clientX,event.clientY);if(target)drop(target);else end()}
 function grips(ids:string[]){return{onPointerDown:(event:PointerEvent<HTMLButtonElement>)=>touchStart(event,ids),onPointerMove:touchMove,onPointerUp:touchEnd,onPointerCancel:end}}
 function move(entry:QueueEntry,delta:number){
  const index=stages.findIndex(stage=>stage.includes(entry.task_id));if(index<0)return
  void saveDrop([entry.task_id],{kind:'insert',index:stages[index].length>1?index+(delta>0?1:0):index+(delta>0?2:-1)})
 }
 function insert(index:number){
  return <div key={`insert-${index}`} data-drop-insert={index} className={`queue-insert ${hover?.kind==='insert'&&hover.index===index?'is-over':''} ${dragging?'is-dragging':''}`}
   onDragOver={event=>{if(drag.current){event.preventDefault();event.stopPropagation();updateHover({kind:'insert',index})}}}
   onDrop={event=>{event.preventDefault();event.stopPropagation();drop({kind:'insert',index})}}><span>松开后单独排在这里</span></div>
 }
 function card(entry:QueueEntry,index?:number,locked=false){
  const canMove=!locked&&movable(entry),chosen=selected?.task_id===entry.task_id,moving=dragging?.ids.includes(entry.task_id),merging=hover?.kind==='merge'&&hover.taskId===entry.task_id
  const status=entry.task_summary?.status||entry.status
  return <article key={entry.task_id} data-queue-target={entry.task_id} data-drop-task={canMove?entry.task_id:undefined} className={`queue-task-card ${chosen?'is-selected':''} ${moving?'is-moving':''} ${merging?'is-merge-target':''}`} draggable={canMove&&!busy}
   onDragStart={event=>{if(!canMove||busy){event.preventDefault();return}event.stopPropagation();begin([entry.task_id]);event.dataTransfer.effectAllowed='move';event.dataTransfer.setData('text/plain',entry.task_id)}} onDragEnd={end}
   onDragOver={event=>{if(drag.current&&canMove){event.preventDefault();event.stopPropagation();updateHover(cardTarget(event,entry,index))}}}
   onDrop={event=>{if(drag.current&&canMove){event.preventDefault();event.stopPropagation();drop(cardTarget(event,entry,index))}}}>
   <button type="button" className="queue-card-grip" aria-label={`拖动 ${entry.task_name}`} disabled={!canMove||busy} {...grips([entry.task_id])}><Icon name={locked?'lock':'menu'} size={15}/></button>
   <button type="button" className="queue-card-main" aria-label={`查看任务摘要 ${entry.task_name}`} aria-pressed={chosen} onClick={()=>select(entry)} onKeyDown={event=>{if(event.altKey&&index!==undefined&&['ArrowUp','ArrowDown'].includes(event.key)){event.preventDefault();move(entry,event.key==='ArrowUp'?-1:1)}}}>
    <span className="queue-card-title"><strong>{entry.task_name}</strong><span className={`queue-card-state ${locked?'is-active':''}`}>{stateNames[status]||status}</span></span>
    <span className="queue-card-project">{entry.project_name}</span><span className="queue-card-device"><Icon name="phone" size={12}/>{entry.device_serial||'未绑定设备'}</span>
    <span className="queue-card-directions">{entry.modules.map(module=>moduleName(module.module)).join(' / ')}</span>
   </button>
  </article>
 }
 function stageGroup(ids:string[],index:number,locked=false){
  const parallel=ids.length>1,merging=hover?.kind==='merge'&&ids.includes(hover.taskId)
  return <section className={`queue-stage ${parallel?'is-parallel':''} ${locked?'is-running':''} ${merging?'is-merge-target':''}`} key={`${locked?'running':'pending'}-${ids.join('/')}`} aria-label={locked?`执行组 ${index+1}`:parallel?`并行组 ${index+1}`:`串行位置 ${index+1}`}>
   {(parallel||locked)&&<header className="queue-stage-heading"><span><Icon name={locked?'activity':'folder'} size={16}/><strong>{locked?'正在执行':'并行组'}</strong><small>{ids.length} 项任务</small></span>{!locked&&<button type="button" className="queue-group-grip" aria-label={`拖动整个并行组 ${index+1}`} disabled={busy} draggable={!busy} onDragStart={event=>{event.stopPropagation();begin(ids);event.dataTransfer.effectAllowed='move';event.dataTransfer.setData('text/plain',ids.join(','))}} onDragEnd={end} {...grips(ids)}><Icon name="menu" size={15}/></button>}</header>}
   <div className={parallel?'queue-parallel-cards':'queue-single-card'}>{ids.map(id=>byId.get(id)).filter((entry):entry is QueueEntry=>!!entry).map(entry=>card(entry,locked?undefined:index,locked))}</div>
  </section>
 }
 const status=selected?.task_summary?.status||selected?.status||''
 return <div className="queue-page">
  <IntegrationHeading eyebrow="EXECUTION WORKSPACE" title="执行队列" description="上下拖动调整顺序，拖到另一张卡片上组成并行组，拖到间隙即可拆出。" action={<ActionButton icon="refresh" disabled={busy} onClick={()=>{setError('');void load()}}>刷新</ActionButton>}/>
  {(error||loadError)&&<IntegrationError retry={()=>{setError('');void load()}}>{error||loadError}</IntegrationError>}
  {!loading&&!supported&&<IntegrationError>当前宿主尚不支持拖动编排，请更新后端。</IntegrationError>}
  <div className="queue-workbench">
   <section className="queue-board panel" aria-label="拖动任务队列">
    <header className="queue-board-heading"><div><h2>执行顺序 <span>{queue.waiting.length} 项等待</span></h2><p>{busy?'正在保存…':queue.dispatch_paused?'编排已保存 · 等待开始执行':'队列按顺序派发'}<span aria-live="polite">{notice&&' · 已同步'}</span></p></div><div>{queue.dispatch_paused||!queue.waiting.length?<ActionButton className="primary" icon="play" disabled={busy||!supported||!queue.waiting.length} onClick={()=>void perform('/api/queue/tasks/start',{revision:queue.revision},'POST','队列已开始派发。')}>开始执行</ActionButton>:<ActionButton icon="pause" disabled={busy||!supported} onClick={()=>void perform('/api/queue/tasks/hold',{revision:queue.revision},'POST','已暂停后续派发，当前回合继续运行。')}>暂停派发</ActionButton>}</div></header>
    <div className="queue-board-content">
     {runningStages.length>0&&<div className="queue-running-groups">{runningStages.map((ids,index)=>stageGroup(ids,index,true))}<p className="queue-board-note">运行中的回合保持原状态；可在右侧暂停任务后调整。</p></div>}
     <div className="queue-pending" aria-label="等待执行的任务">
      {stages.length===0&&<div className="queue-board-empty"><Icon name="route" size={24}/><strong>{loading?'正在读取队列…':'把任务拖到这里排队'}</strong><p>放在间隙中串行，放在卡片上并行。</p></div>}
      {stages.map((ids,index)=><div className="queue-stage-slot" key={ids.join('/')}>{insert(index)}{stageGroup(ids,index)}</div>)}{insert(stages.length)}
      {stages.length===0&&<div data-drop-insert={0} className={`queue-empty-drop ${hover?.kind==='insert'?'is-over':''}`} aria-disabled={busy} onDragOver={event=>{if(drag.current){event.preventDefault();updateHover({kind:'insert',index:0})}}} onDrop={event=>{event.preventDefault();drop({kind:'insert',index:0})}}>拖入任务后自动保存编排</div>}
     </div>
     <div className="queue-board-legend"><span><Icon name="folder" size={14}/>同框并行</span><span><Icon name="route" size={14}/>上下串行</span><span>编辑后点击开始执行；并行组内设备不可重复。</span></div>
     <section data-drop-shelf="true" className={`queue-shelf ${queuedDrag?'is-drop-ready':''} ${hover?.kind==='shelf'?'is-over':''}`} aria-label="未排队任务"
      onDragOver={event=>{if(hasQueuedSource()){event.preventDefault();event.stopPropagation();updateHover({kind:'shelf'})}}}
      onDrop={event=>{if(hasQueuedSource()){event.preventDefault();event.stopPropagation();drop({kind:'shelf'})}}}>
      <header><h3>未排队任务</h3><span>{queuedDrag?'松开后移回未排队 · 保留进度和材料':`${queue.available.length} 项 · 可将排队任务拖回此区域`}</span></header>{queue.available.length?<div className="queue-shelf-cards">{queue.available.map(entry=>card(entry))}</div>:<p className="queue-shelf-empty">没有未排队的任务。</p>}</section>
    </div>
   </section>
   <aside ref={detail} className="queue-detail panel" aria-label="任务情况">
    <header className="queue-detail-heading"><h2>任务情况</h2><span>{selected?'点击卡片切换':'选择一个任务'}</span></header>
    {selected?<>
     <div className="queue-detail-body"><span className={`queue-detail-status ${selected.status==='running'?'is-active':''}`}>{selected.execution_active&&status!=='running'?'回合收尾':stateNames[status]||status}</span><h3>{selected.task_name}</h3><p className="queue-detail-project">{selected.project_name}</p>
      <dl className="queue-detail-facts"><div><dt>执行设备</dt><dd>{selected.device_serial||'未绑定设备'}</dd></div><div><dt>测试方向</dt><dd>{selected.modules.map(module=>moduleName(module.module)).join(' / ')}</dd></div><div><dt>队列位置</dt><dd>{selected.status==='running'?'正在执行':chosenStage>=0?`第 ${chosenStage+1} 组${chosenParallel?' · 并行':' · 串行'}`:'未排队'}</dd></div>{selected.task_summary&&<><div><dt>阶段进度</dt><dd>{selected.task_summary.completed_nodes} / {selected.task_summary.total_nodes}</dd></div><div><dt>发现记录</dt><dd>{selected.task_summary.findings}</dd></div><div><dt>最近更新</dt><dd>{beijingTime(selected.task_summary.updated_at,'short')}</dd></div></>}</dl>
      {selected.task_summary?.goal&&<div className="queue-detail-text"><h4>任务目标</h4><ExpandableText value={selected.task_summary.goal} limit={200}/></div>}
      {selected.task_summary?.summary&&<div className="queue-detail-text"><h4>当前进展</h4><ExpandableText value={selected.task_summary.summary} limit={220}/></div>}
      <ActionButton icon="arrow" onClick={()=>onOpenTask(selected)}>打开任务详情</ActionButton>
     </div>
     <div className="queue-detail-actions">
      {selected.status==='running'?<><p>当前回合执行中，暂停后可重新编排。</p><ActionButton icon="pause" disabled={busy||selected.execution_active&&status!=='running'} onClick={()=>void perform(`/api/tasks/${selected.task_id}/pause`,{},'POST','任务已暂停，待回合退出后可拖动。')}>暂停任务</ActionButton><ActionButton disabled={busy} onClick={()=>void perform(`/api/queue/tasks/${selected.task_id}/cancel`,{})}>停止任务</ActionButton></>:<>
       <h4>排队操作</h4>
       {chosenStage<0?<ActionButton icon="plus" disabled={busy||!movable(selected)} onClick={()=>void saveDrop([selected.task_id],{kind:'insert',index:stages.length})}>加入队列</ActionButton>:<div className="queue-detail-order"><ActionButton disabled={busy||!movable(selected)||!chosenParallel&&chosenStage===0} onClick={()=>move(selected,-1)} aria-label={`上移 ${selected.task_name}`}>{chosenParallel?'单独排在组前':'上移'}</ActionButton><ActionButton disabled={busy||!movable(selected)||!chosenParallel&&chosenStage===stages.length-1} onClick={()=>move(selected,1)} aria-label={`下移 ${selected.task_name}`}>{chosenParallel?'移出并行组':'下移'}</ActionButton><ActionButton icon="close" disabled={busy} onClick={()=>void saveDrop([selected.task_id],{kind:'shelf'})}>移出队列</ActionButton></div>}
       <label className="queue-merge-picker">与另一任务并行<select aria-label="选择要合并的任务" value={mergeId} disabled={busy||!movable(selected)} onChange={event=>setMergeId(event.target.value)}><option value="">选择任务…</option>{eligible.filter(entry=>entry.task_id!==selected.task_id&&!stages[chosenStage]?.includes(entry.task_id)).map(entry=><option key={entry.task_id} value={entry.task_id}>{entry.task_name} · {entry.device_serial||'未绑定设备'}</option>)}</select></label><ActionButton icon="folder" disabled={busy||!mergeId} onClick={()=>void saveDrop([selected.task_id],{kind:'merge',taskId:mergeId})}>合并为并行组</ActionButton>
      </>}
     </div>
    </>:<IntegrationEmpty icon="route" title="还没有任务">创建任务后，可在这里查看摘要并拖动排队。</IntegrationEmpty>}
   </aside>
  </div>
  <div className="queue-live-message" role="status">{dragging?(hover?.kind==='shelf'?'松开后移回未排队，进度和材料保留':hover?.kind==='merge'?'松开后合并为并行组':hover?.kind==='insert'?'松开后独立排队':'拖到卡片中央合并，或拖到间隙独立排队'):notice}</div>
 </div>
}
