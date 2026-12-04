import {useState} from 'react'
import FormDialog from './FormDialog'
import {ActionButton,IntegrationError} from './IntegrationUI'
import {api} from './api'
import type {Task} from './types'

export default function TaskDeleteButton({task,onDeleted,disabled=false}:{task:Task;onDeleted:(id:string)=>void;disabled?:boolean}){
 const [open,setOpen]=useState(false),[busy,setBusy]=useState(false),[error,setError]=useState('')
 const active=['running','queued'].includes(task.status),retry=task.status==='deleting'
 async function remove(){setBusy(true);setError('');try{const result=await api<{deleted:boolean;files_deleted:boolean}>(`/api/tasks/${encodeURIComponent(task.id)}`,{},'DELETE');if(!result.deleted||!result.files_deleted)throw Error('任务删除未完成，请刷新后重试');try{localStorage.removeItem(`baiz:route-view:${task.id}`)}catch{/* Local preferences do not block deletion. */}setOpen(false);onDeleted(task.id)}catch(reason){setError(reason instanceof Error?reason.message:'任务删除失败')}finally{setBusy(false)}}
 return <><ActionButton icon="trash" className="danger" disabled={disabled||busy||active} aria-label={`${retry?'继续删除任务':'删除任务'}：${task.name}`} title={active?'请先暂停或取消任务，并等待执行进程退出':retry?'继续清理未完成的任务删除':'删除任务及本地任务文件'} onClick={()=>{setError('');setOpen(true)}}>{retry?'继续删除':'删除任务'}</ActionButton>
 {open&&<FormDialog title={retry?'继续删除任务？':'删除任务？'} description="此操作不可恢复，请确认任务和本地文件的删除范围。" busy={busy} onClose={()=>setOpen(false)}><div className="modal-fields task-delete-confirm">{error&&<IntegrationError>{error}</IntegrationError>}<p>将永久删除任务 <strong>{task.name}</strong>。</p><ul><li>本地任务目录及其中的源码、临时文件、报告和证据。</li><li>本任务的情报、流量、运行记录及任务专属采集与护栏文件。</li></ul>{task.work_directory&&<code className="task-delete-path">{task.work_directory}</code>}<p className="field-hint">全局样本、已沉淀知识、全局下载和操作日志保留。正在执行、排队或等待设备恢复的任务会被服务端阻止删除。</p>{busy&&<p role="status">正在清理本地任务文件，请等待完成…</p>}</div><div className="modal-footer"><ActionButton disabled={busy} onClick={()=>setOpen(false)}>取消</ActionButton><ActionButton icon="trash" className="danger" disabled={busy} onClick={()=>void remove()}>{busy?'正在删除…':'删除任务和本地文件'}</ActionButton></div></FormDialog>}
 </>
}
