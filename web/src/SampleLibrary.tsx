import {UIDisclosure} from './UIDisclosure'
import {beijingTime} from './time'
import { useState } from 'react'
import FormDialog from './FormDialog'
import { ActionButton,IntegrationError } from './IntegrationUI'
import { Icon } from './Icon'
import { api } from './api'
import type { Sample } from './types'
import './execution-controls.css'
import './resource-index.css'
export default function SampleLibrary({items,onChanged,onCreateTask}:{items:Sample[];onChanged:()=>Promise<unknown>;onCreateTask:(id:string,name:string)=>void}){
 const [renaming,setRenaming]=useState<Sample|null>(null),[deleting,setDeleting]=useState<Sample|null>(null),[name,setName]=useState(''),[busy,setBusy]=useState(false),[error,setError]=useState('')
 async function rename(){if(!renaming)return;setBusy(true);setError('');try{await api(`/api/samples/${encodeURIComponent(renaming.id)}`,{name:name.trim()},'PUT');await onChanged();setRenaming(null)}catch(reason){setError(reason instanceof Error?reason.message:'重命名失败')}finally{setBusy(false)}}
 async function remove(){if(!deleting)return;setBusy(true);setError('');try{await api(`/api/samples/${encodeURIComponent(deleting.id)}`,{},'DELETE');await onChanged();setDeleting(null)}catch(reason){setError(reason instanceof Error?reason.message:'删除失败')}finally{setBusy(false)}}
 return <><div className="sample-index">
  {items.map(sample => {
   const extension = sample.name.match(/\.([a-z0-9]{1,6})$/i)?.[1].toUpperCase()
   return <article className="sample-specimen" key={sample.id} aria-label={sample.name}>
    <div className="specimen-identity">
     <span className="specimen-file" aria-hidden="true">{extension || <Icon name="file" size={18}/>}</span>
     <div className="specimen-name">
      <h3>{sample.name}{sample.version_name && <span className="specimen-version" title={`版本 ${sample.version_name}`}>v{sample.version_name}</span>}</h3>
      <div className="specimen-meta">
       <span>{sample.platform}</span><span>{(sample.size/1024/1024).toFixed(2)} MiB</span>
       {sample.source && <span>{sample.source === 'wandoujia' ? '豌豆荚' : sample.source}</span>}
      </div>
     </div>
    </div>
    <time className="specimen-date" dateTime={sample.created_at}>{beijingTime(sample.created_at,'full')}</time>
    <div className="specimen-actions">
     <ActionButton onClick={() => onCreateTask(sample.id,sample.name)}>创建分析任务</ActionButton>
     <a className="button" href={`/api/samples/${encodeURIComponent(sample.id)}/download`} download><Icon name="download" size={15}/>下载</a>
      <ActionButton icon="edit" disabled={busy} aria-label={`重命名 ${sample.name}`} onClick={() => {setRenaming(sample);setName(sample.name);setError('')}}>重命名</ActionButton>
      <ActionButton icon="trash" className="danger" disabled={busy} aria-label={`删除样本 ${sample.name}`} onClick={() => {setDeleting(sample);setError('')}}>删除</ActionButton>
    </div>
    <UIDisclosure className="specimen-details" title="文件信息">
     <dl><div><dt>SHA256</dt><dd><code>{sample.sha256}</code></dd></div>
      {sample.package_name && <div><dt>包名</dt><dd><code>{sample.package_name}</code></dd></div>}
     </dl>
    </UIDisclosure>
   </article>
  })}
 </div>
 {renaming&&<FormDialog title="重命名样本" description="修改显示文件名，样本内容、哈希与文件类型保持原值。" onClose={()=>setRenaming(null)} busy={busy}><form onSubmit={e=>{e.preventDefault();void rename()}}><div className="modal-fields">{error&&<IntegrationError>{error}</IntegrationError>}<label>样本名称<input autoFocus required maxLength={200} value={name} onChange={e=>setName(e.target.value)}/></label><p className="field-hint">缺少原扩展名时会自动补齐。</p></div><div className="modal-footer"><ActionButton disabled={busy} onClick={()=>setRenaming(null)}>取消</ActionButton><ActionButton type="submit" className="primary" disabled={busy||!name.trim()}>{busy?'保存中…':'保存名称'}</ActionButton></div></form></FormDialog>}
 {deleting&&<FormDialog title="删除样本？" description="删除样本库记录及原始样本文件，项目和任务目录中的文件保留。" onClose={()=>setDeleting(null)} busy={busy}><div className="modal-fields">{error&&<IntegrationError>{error}</IntegrationError>}<p>将删除 <strong>{deleting.name}</strong>。</p><p className="field-hint">被任务引用的样本会阻止删除，以保留恢复和复核所需的材料。</p></div><div className="modal-footer"><ActionButton disabled={busy} onClick={()=>setDeleting(null)}>取消</ActionButton><ActionButton icon="trash" className="danger" disabled={busy} onClick={()=>void remove()}>{busy?'删除中…':'确认删除样本'}</ActionButton></div></FormDialog>}
 </>
}
