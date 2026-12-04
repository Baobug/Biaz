import {useState,type FormEvent} from 'react'
import {api} from './api'
import FormDialog from './FormDialog'
import TaskGoalField from './TaskGoalField'
import type {Task} from './types'

export default function TaskGoalEditor({task}:{task:Task}){
 const [open,setOpen]=useState(false),[busy,setBusy]=useState(false),[goal,setGoal]=useState(''),[hash,setHash]=useState(''),[error,setError]=useState(''),[notice,setNotice]=useState('')
 const active=['running','queued','deleting'].includes(task.status)
 async function edit(){
  setOpen(true);setBusy(true);setError('');setNotice('');setHash('')
  try{const current=await api<{goal:string;goal_hash:string}>(`/api/tasks/${encodeURIComponent(task.id)}/goal`);setGoal(current.goal);setHash(current.goal_hash)}
  catch(reason){setError(reason instanceof Error?reason.message:'无法读取验收目标')}
  finally{setBusy(false)}
 }
 async function save(event:FormEvent){
  event.preventDefault();if(!hash||active||busy)return
  setBusy(true);setError('')
  try{await api(`/api/tasks/${encodeURIComponent(task.id)}/goal`,{goal,expected_goal_hash:hash,reason:'用户在任务工作台调整验收目标'},'PUT');setOpen(false);setNotice('验收目标已更新，原证据和已复现候选保留；任务不会自动启动。')}
  catch(reason){setError(reason instanceof Error?reason.message:'更新验收目标失败')}
  finally{setBusy(false)}
 }
 return <div className="task-goal-editor">
  <button type="button" className="button" disabled={active||busy} title={active?'请先暂停任务，并等待当前回合退出':undefined} onClick={()=>void edit()}>调整验收目标</button>
  {notice&&<p role="status">{notice}</p>}
  {open&&<FormDialog title="调整验收目标" description="修改会保留旧目标、证据和候选，重新核对验收。恢复默认目标将采用当前授权测试环境；只有明确要求时才追加生产复验。" busy={busy} onClose={()=>setOpen(false)}><form onSubmit={event=>void save(event)}><div className="modal-fields">
   {error&&<p role="alert" className="field-error">{error}</p>}
   <fieldset disabled={busy}><TaskGoalField module={task.module} value={goal} onChange={setGoal} hasDirection={!!hash}/></fieldset>
  </div><div className="form-actions"><button type="button" className="button" disabled={busy} onClick={()=>setOpen(false)}>取消</button><button type="submit" className="button primary" disabled={busy||active||!hash||!goal.trim()}>{busy?'处理中…':'保存目标'}</button></div></form></FormDialog>}
 </div>
}
