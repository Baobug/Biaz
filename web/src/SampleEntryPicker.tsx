import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react'
import { Icon } from './Icon'
import type { Sample } from './types'
import './sample-entry.css'

const sourceNames: Record<string,string> = { runtime_capture:'设备采集',store_download:'应用商店',wandoujia:'应用商店 · 豌豆荚',upload:'手动上传' }
export const isAndroidAPK=(sample:Sample)=>sample.platform==='android'&&/\.apk$/i.test(sample.name)
function formatSize(size:number):string {
  if(size>=1<<20)return `${(size/(1<<20)).toFixed(1)} MiB`
  if(size>=1<<10)return `${(size/(1<<10)).toFixed(1)} KiB`
  return `${size} B`
}
function describe(sample:Sample):string {
  return [sample.package_name,sample.version_name&&`v${sample.version_name}`,formatSize(sample.size),sourceNames[sample.source||'upload']||sample.source].filter(Boolean).join(' · ')
}

export default function SampleEntryPicker({samples,value,onChange,label,hint,optional=false}:{optional?:boolean;samples:Sample[];value:string;onChange:(value:string)=>void;label:string;hint?:string}) {
  const [picking,setPicking]=useState(false),[filter,setFilter]=useState('')
  const id=useId(),titleId=`${id}-title`,listId=`${id}-list`,hintId=`${id}-hint`
  const search=useRef<HTMLInputElement>(null),list=useRef<HTMLDivElement>(null),trigger=useRef<HTMLButtonElement>(null),wasOpen=useRef(false)
  const isSample=value.startsWith('sample:')&&value.length>7
  const selected=isSample?samples.find(item=>item.id===value.slice(7)):undefined
  const eligible=samples.filter(isAndroidAPK),query=filter.trim().toLocaleLowerCase()
  const visible=eligible.filter(item=>`${item.name} ${item.package_name||''} ${item.version_name||''} ${item.sha256}`.toLocaleLowerCase().includes(query))
  const selectedIndex=visible.findIndex(item=>value===`sample:${item.id}`)
  const tabIndex=selectedIndex>=0?selectedIndex:0

  useEffect(()=>{
    if(picking)search.current?.focus()
    else if(wasOpen.current)trigger.current?.focus()
    wasOpen.current=picking
  },[picking])
  function open(){setFilter('');setPicking(current=>!current)}
  function choose(item:Sample){onChange(`sample:${item.id}`);setPicking(false);setFilter('')}
  function focusOption(index:number){list.current?.querySelectorAll<HTMLElement>('[role=option]')[index]?.focus()}
  function move(event:KeyboardEvent<HTMLDivElement>){
    const options=Array.from(list.current?.querySelectorAll<HTMLElement>('[role=option]')||[])
    if(!options.length||!['ArrowDown','ArrowUp','Home','End'].includes(event.key))return
    event.preventDefault()
    const current=options.indexOf(document.activeElement as HTMLElement)
    const next=event.key==='Home'?0:event.key==='End'?options.length-1:event.key==='ArrowDown'?(current+1)%options.length:(current-1+options.length)%options.length
    options.forEach((option,index)=>{option.tabIndex=index===next?0:-1})
    options[next]?.focus()
  }
  const pickerAttributes={'aria-haspopup':'listbox' as const,'aria-expanded':picking,'aria-controls':picking?listId:undefined}
  return <div className="sample-entry-picker" role="group" aria-labelledby={titleId} aria-describedby={hint?hintId:undefined}>
    <div className="sample-entry-title"><Icon name="box" size={16}/><strong id={titleId}>{label}</strong><span className="sample-entry-required">{optional?'可选':'必选'}</span></div>
    {isSample?<div className="sample-entry-chip">
      <div className="sample-entry-icon"><Icon name="box" size={19}/></div>
      <div className="sample-entry-meta"><strong>{selected?.name||'已选择采集样本'}</strong><span>{selected?describe(selected):'样本信息尚未同步，可刷新列表或重新选择。'}</span>{selected?.sha256&&<code title={selected.sha256}>SHA256 {selected.sha256.slice(0,12)}…</code>}</div>
      <button ref={trigger} type="button" className="button sample-entry-swap" {...pickerAttributes} onClick={open}>{picking?'收起':'更换'}</button>
      <button type="button" className="icon-button sample-entry-clear" aria-label={`清除${label}`} onClick={()=>{onChange('');setFilter('');setPicking(false)}}><Icon name="close" size={16}/></button>
    </div>:<div className="sample-entry-empty"><button ref={trigger} type="button" className="button primary" {...pickerAttributes} onClick={open}><Icon name="box" size={17}/>从样本库选择 APK</button><span className="field-hint">尚未选择样本</span></div>}
    {selected&&!isAndroidAPK(selected)&&<p className="field-error" role="alert">当前样本不是 Android APK，请重新选择。</p>}
    {picking&&<div className="sample-entry-panel" onKeyDown={event=>{if(event.key==='Escape'){event.preventDefault();event.stopPropagation();setPicking(false)}}}>
      <div className="sample-entry-search"><Icon name="search" size={16}/><input ref={search} aria-label="搜索样本" value={filter} onChange={event=>setFilter(event.target.value)} placeholder="搜索文件名、包名、版本或哈希" onKeyDown={event=>{if(event.key==='Enter'){event.preventDefault();if(visible[0])choose(visible[0])}else if(event.key==='ArrowDown'&&visible.length){event.preventDefault();focusOption(0)}}}/></div>
      <div className="sample-entry-count"><span>Android APK</span><span>{visible.length} / {eligible.length} 个样本</span></div>
      <div ref={list} id={listId} className="sample-entry-list" role="listbox" aria-label={`${label}列表`} onKeyDown={move}>
        {visible.length?visible.map((item,index)=><button type="button" key={item.id} role="option" tabIndex={index===tabIndex?0:-1} aria-selected={value===`sample:${item.id}`} className={`sample-entry-option ${value===`sample:${item.id}`?'selected':''}`} onClick={()=>choose(item)}><span className="sample-entry-option-heading"><strong>{item.name}</strong>{value===`sample:${item.id}`&&<Icon name="check" size={15}/>}</span><span>{describe(item)}</span><code title={item.sha256}>SHA256 {item.sha256.slice(0,12)}…</code></button>):<div className="sample-entry-no-results"><Icon name="box" size={23}/><strong>{eligible.length?'没有匹配的样本':'暂无可选 Android APK'}</strong><p>{eligible.length?'试试其他文件名、包名或版本。':'可在「样本库」上传 APK，或展开资源采集从设备拉取。'}</p></div>}
      </div>
    </div>}
    {hint&&<span className="field-hint" id={hintId}>{hint}</span>}
  </div>
}
