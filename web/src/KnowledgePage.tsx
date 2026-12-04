import {beijingTime} from './time'
import { useEffect, useRef, useState } from 'react'
import ReactMarkdown from 'react-markdown'
import { api } from './api'
import { Icon } from './Icon'
import FormDialog from './FormDialog'
import { ActionButton, IntegrationHeading, IntegrationEmpty, IntegrationError } from './IntegrationUI'
import type { Knowledge } from './types'
import './knowledge.css'
import './resource-index.css'

type Preview = {items:Knowledge[];sources:string[];total:number}
const reason=(error:unknown)=>error instanceof Error?error.message:'操作失败，请重试'
const date=(value:string)=>beijingTime(value,'full')
const shortDate=(value:string)=>beijingTime(value,'date')
function contentPreview(content:string){
 return content.replace(/```[\s\S]*?```/g,' ').replace(/!\[([^\]]*)\]\([^)]*\)/g,'$1').replace(/\[([^\]]+)\]\([^)]*\)/g,'$1').replace(/^\s*#{1,6}\s+.*$/gm,' ').replace(/^\s*[-*+>]\s*/gm,'').replace(/[*_`~|]/g,'').replace(/\s+/g,' ').trim().slice(0,240)||''
}
function AllCheckbox({checked,partial,onChange,label,disabled=false}:{checked:boolean;partial:boolean;onChange:()=>void;label:string;disabled?:boolean}){
 const ref=useRef<HTMLInputElement>(null)
 useEffect(()=>{if(ref.current)ref.current.indeterminate=partial},[partial])
 return <label className="knowledge-check"><input ref={ref} type="checkbox" checked={checked} disabled={disabled} onChange={onChange}/>{label}</label>
}
function saveBlob(blob:Blob,filename:string){const url=URL.createObjectURL(blob),link=document.createElement('a');link.href=url;link.download=filename;link.click();URL.revokeObjectURL(url)}
export default function KnowledgePage({items,onChanged,onOpenSource,hasSource}:{items:Knowledge[];onChanged:()=>Promise<unknown>;onOpenSource:(item:Knowledge)=>void;hasSource:(item:Knowledge)=>boolean}){
 const [query,setQuery]=useState(''),[category,setCategory]=useState(''),[format,setFormat]=useState('json')
 const [selected,setSelected]=useState<Set<string>>(new Set()),[busy,setBusy]=useState(''),[error,setError]=useState(''),[notice,setNotice]=useState('')
 const [readingId,setReadingId]=useState<string|null>(null)
 const [preview,setPreview]=useState<Preview|null>(null),[importSelection,setImportSelection]=useState<Set<number>>(new Set()),[importError,setImportError]=useState(''),[deleting,setDeleting]=useState<string[]|null>(null),[deleteError,setDeleteError]=useState('')
 const fileInput=useRef<HTMLInputElement>(null),active=useRef(true)
 useEffect(()=>{active.current=true;return()=>{active.current=false}},[])
 useEffect(()=>{setSelected(current=>{const valid=new Set(items.map(item=>item.id)),next=new Set([...current].filter(id=>valid.has(id)));return next.size===current.size?current:next})},[items])
 useEffect(()=>{if(category&&!items.some(item=>item.category===category))setCategory('')},[items,category])
 const categories=[...new Set(items.map(item=>item.category))].sort()
 const shown=items.filter(item=>(!category||item.category===category)&&`${item.title}\n${item.topic}\n${item.category}\n${item.content}`.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase()))
 const visibleSelected=shown.filter(item=>selected.has(item.id)).length
 const reading=items.find(item=>item.id===readingId)
 function toggle(id:string){setSelected(current=>{const next=new Set(current);if(next.has(id))next.delete(id);else next.add(id);return next})}
 function toggleAll(){setSelected(current=>{const next=new Set(current),all=shown.length>0&&shown.every(item=>current.has(item.id));for(const item of shown){if(all)next.delete(item.id);else next.add(item.id)}return next})}
 async function inspectFiles(files:FileList|null){
  if(!files?.length)return
  const body=new FormData();for(const file of Array.from(files))body.append('files',file)
  setBusy('preview');setError('');setNotice('')
  try{const result=await api<Preview>('/api/knowledge/import/preview',body);if(active.current){setPreview(result);setImportSelection(new Set(result.items.map((_,index)=>index)));setImportError('')}}catch(error){if(active.current)setError(reason(error))}finally{if(active.current)setBusy('');if(fileInput.current)fileInput.current.value=''}
 }
 async function importSelected(){
  if(!preview||!importSelection.size)return
  setBusy('import');setImportError('')
  try{const result=await api<{imported:number;skipped:number}>('/api/knowledge/import',{items:preview.items.filter((_,index)=>importSelection.has(index))});if(active.current){setPreview(null);setNotice(`已导入 ${result.imported} 条知识，跳过 ${result.skipped} 条重复内容`);await onChanged()}}catch(error){if(active.current)setImportError(reason(error))}finally{if(active.current)setBusy('')}
 }
 async function exportSelected(){
  setBusy('export');setError('');setNotice('')
  try{const response=await fetch('/api/knowledge/export',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({ids:[...selected],format})});if(!response.ok){const problem=await response.json().catch(()=>({}));throw new Error(problem.error||'导出失败')};saveBlob(await response.blob(),`baiz-knowledge.${format}`);if(active.current)setNotice(`已导出 ${selected.size} 条知识`)}catch(error){if(active.current)setError(reason(error))}finally{if(active.current)setBusy('')}
 }
 async function deleteSelected(){
  if(!deleting)return
  setBusy('delete');setDeleteError('')
  try{const result=await api<{deleted:number}>('/api/knowledge/delete',{ids:deleting});if(active.current){setSelected(current=>new Set([...current].filter(id=>!deleting.includes(id))));setDeleting(null);setNotice(`已删除 ${result.deleted} 条知识`);await onChanged()}}catch(error){if(active.current)setDeleteError(reason(error))}finally{if(active.current)setBusy('')}
 }
 return <div className="knowledge-page knowledge-index">
  <IntegrationHeading eyebrow="KNOWLEDGE BASE" title="知识库" description="收录项目审查经验、验证方法和导入的知识条目。" action={<><a className="button" href="/api/knowledge/guide" target="_blank" rel="noopener noreferrer"><Icon name="book" size={17}/>AI 导览</a><ActionButton icon="file" disabled={!!busy} onClick={()=>saveBlob(new Blob(['\ufefftitle,category,topic,content\n知识标题,移动安全,验证方法,"填写方法、适用条件与限制"\n'],{type:'text/csv;charset=utf-8'}),'baiz-knowledge-template.csv')}>CSV 模板</ActionButton><ActionButton className="primary" icon="upload" disabled={!!busy} onClick={()=>fileInput.current?.click()}>{busy==='preview'?'正在解析…':'导入知识'}</ActionButton></>}/>
  <input className="knowledge-file-input" ref={fileInput} type="file" multiple accept=".csv,.json,.zip" aria-label="导入知识文件" onChange={event=>void inspectFiles(event.target.files)}/>
  {error&&<IntegrationError>{error}</IntegrationError>}{notice&&<div className="integration-notice" role="status"><Icon name="check" size={17}/>{notice}</div>}
  <section className="knowledge-tools panel" aria-label="知识筛选与批量操作">
   <div className="knowledge-filters"><div className="search-input"><Icon name="search" size={17}/><input aria-label="搜索知识" placeholder="搜索标题、分类、主题或正文" value={query} onChange={event=>setQuery(event.target.value)}/></div><select aria-label="知识分类" value={category} onChange={event=>setCategory(event.target.value)}><option value="">全部分类</option>{categories.map(value=><option key={value}>{value}</option>)}</select><span className="muted tiny">{shown.length} / {items.length} 条知识</span></div>
   <div className="knowledge-bulk"><AllCheckbox checked={shown.length>0&&visibleSelected===shown.length} partial={visibleSelected>0&&visibleSelected<shown.length} disabled={!!busy||!shown.length} label="全选当前结果" onChange={toggleAll}/><span className="tiny muted">已选 {selected.size} 条</span>{selected.size>0&&<button className="inline-link" disabled={!!busy} onClick={()=>setSelected(new Set())}>清空选择</button>}<div className="knowledge-bulk-actions"><select aria-label="知识导出格式" value={format} onChange={event=>setFormat(event.target.value)}><option value="json">JSON</option><option value="csv">CSV</option><option value="zip">ZIP</option></select><ActionButton icon="download" disabled={!!busy||!selected.size} onClick={()=>void exportSelected()}>{busy==='export'?'导出中…':'导出所选'}</ActionButton><ActionButton className="danger" icon="trash" disabled={!!busy||!selected.size} onClick={()=>{setDeleting([...selected]);setDeleteError('')}}>删除所选</ActionButton></div></div>
  </section>
  {shown.length ? <div className="knowledge-entries" aria-label="知识条目">
   {shown.map(item => <article className={`knowledge-entry${selected.has(item.id) ? ' is-selected' : ''}`} key={item.id} aria-label={item.title}>
    <div className="entry-taxonomy">
     <label className="entry-selection"><input type="checkbox" aria-label={`选择 ${item.title}`} checked={selected.has(item.id)} disabled={!!busy} onChange={() => toggle(item.id)}/></label>
     <div><strong>{item.category || '未分类'}</strong>{item.topic && <span>{item.topic}</span>}</div>
    </div>
    <div className="entry-body">
     <h2><button type="button" onClick={() => setReadingId(item.id)}>{item.title}</button></h2>
     <p>{contentPreview(item.content)}</p>
     <div className="entry-source">
      {hasSource(item) ? <button type="button" className="inline-link" onClick={() => onOpenSource(item)}><Icon name="link" size={13}/>来源任务</button> : <span>{item.task_id ? '来源任务不可用' : '外部导入'}</span>}
      <time dateTime={item.created_at} title={date(item.created_at)}>{shortDate(item.created_at)}</time>
     </div>
    </div>
    <div className="entry-actions">
     <button type="button" className="entry-read" aria-label={`阅读全文 ${item.title}`} onClick={() => setReadingId(item.id)}>阅读全文<Icon name="arrow" size={15}/></button>
     <button type="button" className="icon-button" aria-label={`删除知识 ${item.title}`} disabled={!!busy} onClick={() => {setDeleting([item.id]);setDeleteError('')}}><Icon name="trash" size={15}/></button>
    </div>
   </article>)}
  </div> : <section className="register-empty"><IntegrationEmpty icon="book" title={items.length ? '没有符合条件的知识' : '暂无知识条目'}>{items.length ? '调整关键词或分类后重试。' : '可在任务报告中保存知识，也可导入 CSV、JSON 或 ZIP。'}</IntegrationEmpty></section>}
  {reading&&<div className="knowledge-reader-dialog"><FormDialog title={reading.title} description={`${reading.category||'未分类'}${reading.topic?` / ${reading.topic}`:''}`} onClose={()=>setReadingId(null)}><div className="knowledge-reader-meta"><span><Icon name="clock" size={14}/>{date(reading.created_at)}</span><span>{reading.task_id?'来自任务沉淀':'外部导入'}</span></div><div className="knowledge-reader-body markdown" role="document" aria-label="知识正文" tabIndex={0}><ReactMarkdown>{reading.content}</ReactMarkdown></div><div className="modal-footer">{hasSource(reading)&&<ActionButton icon="link" onClick={()=>{onOpenSource(reading);setReadingId(null)}}>来源任务</ActionButton>}<ActionButton onClick={()=>setReadingId(null)}>关闭阅读</ActionButton></div></FormDialog></div>}
  <p className="knowledge-help">支持同时选择多个文件，预览后勾选导入；相同标题、分类、主题和正文会自动去重。每批最多 1000 条、32 MiB。CSV 使用 UTF-8，标题和内容必填。</p>
  {preview&&<FormDialog title="导入知识" description="勾选要入库的条目，确认后立即可供任务检索；相同内容自动跳过。" busy={!!busy} onClose={()=>setPreview(null)}><div className="modal-fields">{importError&&<IntegrationError>{importError}</IntegrationError>}<div className="knowledge-preview-heading"><AllCheckbox checked={importSelection.size===preview.items.length} partial={importSelection.size>0&&importSelection.size<preview.items.length} disabled={!!busy} label="全选导入条目" onChange={()=>setImportSelection(current=>current.size===preview.items.length?new Set():new Set(preview.items.map((_,index)=>index)))}/><span>已选 {importSelection.size} / {preview.items.length} 条</span></div><div className="knowledge-import-list">{preview.items.map((item,index)=><article key={index}><label><input type="checkbox" aria-label={`导入 ${item.title}`} checked={importSelection.has(index)} disabled={!!busy} onChange={()=>setImportSelection(current=>{const next=new Set(current);if(next.has(index))next.delete(index);else next.add(index);return next})}/><span><strong>{item.title}</strong><small>{item.category} / {item.topic} · {preview.sources[index]}</small></span></label><details><summary>预览正文</summary><pre>{item.content}</pre></details></article>)}</div></div><div className="modal-footer"><ActionButton disabled={!!busy} onClick={()=>setPreview(null)}>取消</ActionButton><ActionButton className="primary" icon="upload" disabled={!!busy||!importSelection.size} onClick={()=>void importSelected()}>{busy==='import'?'导入中…':`导入所选 ${importSelection.size} 条`}</ActionButton></div></FormDialog>}
  {deleting&&<FormDialog title="删除知识？" description="删除后新检索不再返回这些知识，来源任务、报告和执行历史继续保留。" busy={!!busy} onClose={()=>setDeleting(null)}><div className="modal-fields">{deleteError&&<IntegrationError>{deleteError}</IntegrationError>}<p>将删除 <strong>{deleting.length}</strong> 条知识。此操作无法撤销，可以先导出备份。</p><ul className="knowledge-delete-list">{deleting.slice(0,5).map(id=><li key={id}>{items.find(item=>item.id===id)?.title||id}</li>)}{deleting.length>5&&<li>以及其余 {deleting.length-5} 条</li>}</ul></div><div className="modal-footer"><ActionButton disabled={!!busy} onClick={()=>setDeleting(null)}>取消</ActionButton><ActionButton className="danger" icon="trash" disabled={!!busy} onClick={()=>void deleteSelected()}>{busy==='delete'?'删除中…':'确认删除知识'}</ActionButton></div></FormDialog>}
 </div>
}
