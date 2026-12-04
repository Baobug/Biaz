import { deviceDisplayName } from './deviceName'
import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { api } from './api'
import { Icon } from './Icon'
import type { Device, Inventory } from './DevicesPage'

export default function DevicePicker({value,onChange,disabled=false,label='执行设备 / 模拟器',required=true,hideLabel=false,confirm}:{value:string;onChange:(serial:string)=>void;disabled?:boolean;label?:string;required?:boolean;hideLabel?:boolean;confirm?:{onClick:()=>void;disabled?:boolean;busy?:boolean}}){
 const id=useId()
 const [devices,setDevices]=useState<Device[]>([]),[error,setError]=useState(''),[loading,setLoading]=useState(true),[initialized,setInitialized]=useState(false)
 const mounted=useRef(false),inFlight=useRef(false)
 const refresh=useCallback(async()=>{
  if(inFlight.current)return
  inFlight.current=true;setLoading(true)
  try{
   const data=await api<Inventory>('/api/devices')
   if(mounted.current){setDevices((data.devices||[]).filter(device=>device.registered));setError('')}
  }catch(reason){if(mounted.current)setError(reason instanceof Error?reason.message:'无法读取设备')}
  finally{inFlight.current=false;if(mounted.current){setLoading(false);setInitialized(true)}}
 },[])
 useEffect(()=>{mounted.current=true;void refresh();return()=>{mounted.current=false}},[refresh])
 return <div className={`device-picker ${confirm?'device-picker--confirm':''}`} aria-busy={loading}>
  <div className={`device-picker-heading ${hideLabel?'sr-only':''}`}><label htmlFor={id}>{label}</label>{required&&<span className="required-mark">必选</span>}</div>
  <div className="device-picker-controls">
   <select id={id} aria-label={label} required={required} disabled={disabled||!initialized} value={value} onChange={e=>onChange(e.target.value)}>
    <option value="">{!initialized?'正在读取设备…':'请选择已注册设备或模拟器'}</option>
    {value&&!devices.some(device=>device.serial===value)&&<option value={value} disabled>{value} · 未发现或未注册</option>}
    {devices.map(device=><option key={device.serial} value={device.serial}>{deviceDisplayName(device)} · {device.serial} · {device.state==='online'?'在线':device.state==='unauthorized'?'未授权':'离线'}</option>)}
   </select>
   <span className="device-picker-arrow" aria-hidden="true"><Icon name="chevron" size={14}/></span>
   {confirm?<button type="button" className="button primary icon-button device-picker-confirm" disabled={loading||disabled||confirm.disabled||confirm.busy||!devices.some(device=>device.serial===value)} title="保存所选执行设备" onClick={confirm.onClick}>{confirm.busy?'保存中…':'确定'}</button>:<button type="button" className="icon-button" disabled={loading||disabled} aria-label="刷新可选设备" title={loading?'正在刷新设备列表':'刷新设备列表'} onClick={()=>void refresh()}><Icon name="refresh" size={16}/></button>}
  </div>
  <span className="sr-only" role="status">{initialized&&loading?'正在刷新设备列表':''}</span>
  {error&&<p role="alert" className="field-error">{error}</p>}
  {initialized&&!error&&!devices.length&&<p className="field-hint">还没有已注册设备，请先到「设备与模拟器」注册真机或模拟器。</p>}
 </div>
}
