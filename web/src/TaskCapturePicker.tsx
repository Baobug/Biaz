import { useEffect, useRef, useState } from 'react'
import { api } from './api'
import DeviceAppPicker from './DeviceAppPicker'
import { ActionButton, IntegrationError } from './IntegrationUI'

type Resource = { id:string; name:string; kind:string; size:number; sha256:string; sample_id?:string }
type Capture = { id:string; serial:string; package:string; status:string; files:Resource[]; warnings:string[]; error?:string; created_at:string }
const captureStates:Record<string,string>={running:'采集中',completed:'已完成',partial:'部分完成',failed:'采集失败',cancelled:'已取消',interrupted:'服务曾中断'}
const settled=(status?:string)=>!!status&&['completed','partial','failed','cancelled','interrupted'].includes(status)
const errorText=(error:unknown)=>error instanceof Error?error.message:'请求失败，请重试'

export default function TaskCapturePicker({projectId,serial,module,onPick}:{projectId:string;serial:string;module?:'backend'|'reverse'|'both';onPick?:(entry:string)=>void}) {
  const [selected,setSelected]=useState('')
  const [capturing,setCapturing]=useState(false),[captureError,setCaptureError]=useState(''),[job,setJob]=useState<Capture>()
  const [pollError,setPollError]=useState(''),[pollRevision,setPollRevision]=useState(0)
  const active=useRef(false),captureRequest=useRef(0),posting=useRef(false)
  const key=JSON.stringify([projectId,serial]),current=useRef(key);current.current=key
  useEffect(()=>{active.current=true;return()=>{active.current=false;captureRequest.current++}},[])
  useEffect(()=>{
    captureRequest.current++;posting.current=false
    setSelected('');setJob(undefined);setCaptureError('');setPollError('');setCapturing(false)
  },[key])
  const jobId=job?.id,jobStatus=job?.status
  useEffect(()=>{
    if(!jobId||settled(jobStatus))return
    let stopped=false,inFlight=false
    const version=captureRequest.current
    const check=async()=>{
      if(inFlight)return
      inFlight=true
      try{
        const list=await api<Capture[]>(`/api/resources?project_id=${encodeURIComponent(projectId)}`)
        if(!active.current||stopped||current.current!==key||captureRequest.current!==version)return
        if(!Array.isArray(list))throw new Error('采集状态响应无效，请重试')
        const next=list.find(item=>item.id===jobId)
        if(!next)throw new Error('未找到当前采集记录，已保留最后状态')
        setJob(previous=>previous?.id===jobId?next:previous);setPollError('')
      }catch(error){if(active.current&&!stopped&&current.current===key&&captureRequest.current===version)setPollError(errorText(error))}
      finally{inFlight=false}
    }
    void check()
    const timer=window.setInterval(()=>void check(),2000)
    return()=>{stopped=true;clearInterval(timer)}
  },[jobId,jobStatus,projectId,key,pollRevision])
  async function capture(){
    if(!serial||!projectId||!selected||posting.current||(job&&!settled(job.status)))return
    const version=++captureRequest.current
    posting.current=true;setCapturing(true);setCaptureError('');setPollError('');setJob(undefined)
    try{
      const created=await api<Capture>('/api/resources',{project_id:projectId,serial,package:selected,apks:true,logs:false})
      if(active.current&&current.current===key&&captureRequest.current===version)setJob(created)
    }catch(error){if(active.current&&current.current===key&&captureRequest.current===version)setCaptureError(errorText(error))}
    finally{if(active.current&&current.current===key&&captureRequest.current===version){posting.current=false;setCapturing(false)}}
  }
  const running=!!job&&!settled(job.status)
  return <fieldset className="task-capture-picker">
    <legend>应用资源采集 <span>可选操作 · 按需读取应用并采集安装包</span></legend>
    <p className="field-hint">使用设备 {serial||'（请先选择设备）'}，点击后才读取应用列表。</p>
    <DeviceAppPicker key={key} serial={serial} value={selected} onChange={setSelected} disabled={!projectId||capturing||running}/>
    <div className="capture-actions"><ActionButton className="primary" icon="box" disabled={!selected||capturing||running} onClick={()=>void capture()}>{capturing?'提交中…':'采集 APK 并入库'}</ActionButton></div>
    {captureError&&<IntegrationError>{captureError}</IntegrationError>}
    {job&&<div className="capture-job">
      <div className="capture-heading"><strong>{job.package}</strong><span className={job.status==='completed'?'live-tag':'type-tag'}>{captureStates[job.status]||job.status}</span></div>
      {job.error&&<p className="field-error">{job.error}</p>}
      {(job.warnings||[]).map((warning,index)=><p className="field-hint" key={index}>{warning}</p>)}
      {pollError&&<IntegrationError retry={()=>setPollRevision(value=>value+1)}>{pollError}</IntegrationError>}
      {settled(job.status)&&((job.files||[]).some(file=>file.sample_id)?<div className="capture-samples">{job.files.filter(file=>file.sample_id).map(file=><div className="resource-file" key={file.id}><div><strong>{file.name}</strong><p>{(file.size/1024).toFixed(1)} KiB · 已入样本库</p></div>{onPick?<ActionButton icon="check" onClick={()=>onPick(`sample:${file.sample_id}`)}>{module==='both'?'用作测试样本与客户端入口':module==='backend'?'用作测试样本':'用作入口'}</ActionButton>:<a className="button" href="#samples">查看样本库</a>}</div>)}</div>:<p className="field-hint">本次采集没有可用的 APK 样本。</p>)}
    </div>}
    <p className="field-hint">采集不会启动应用或切换 Root；APK 与整批采集不设大小上限，传输无进展时自动停止并清理未完成文件。样本入库后手动选择用于本任务。</p>
  </fieldset>
}
