import {useEffect,useRef,useState} from 'react'
import {api} from './api'
import {Icon} from './Icon'
import {ActionButton,IntegrationError} from './IntegrationUI'

type Application={package:string;name:string}
export default function DeviceAppPicker({serial,value,onChange,disabled=false}:{serial:string;value:string;onChange:(pkg:string)=>void;disabled?:boolean}){
 const [apps,setApps]=useState<Application[]>([]),[filter,setFilter]=useState(''),[loading,setLoading]=useState(false),[loaded,setLoaded]=useState(false),[error,setError]=useState(''),[warning,setWarning]=useState('')
 const active=useRef(false),request=useRef(0),current=useRef(serial);current.current=serial
 useEffect(()=>{active.current=true;return()=>{active.current=false;request.current++}},[])
 useEffect(()=>{request.current++;setApps([]);setFilter('');setLoading(false);setLoaded(false);setError('');setWarning('');onChange('')},[serial,onChange])
 async function load(){
  if(!serial||disabled)return
  const version=++request.current,source=serial
  setLoading(true);setLoaded(false);setError('');setWarning('');setApps([]);onChange('')
  try{
   const data=await api<{serial:string;packages:string[];apps?:Application[];warning?:string}>(`/api/devices/${encodeURIComponent(serial)}/packages`)
   if(!active.current||current.current!==source||request.current!==version)return
   if(data.serial!==source||!Array.isArray(data.packages))throw new Error('设备应用列表响应无效，请刷新重试')
   const names=new Map((data.apps||[]).filter(app=>typeof app.package==='string'&&typeof app.name==='string').map(app=>[app.package,app.name]))
   setApps(data.packages.filter(pkg=>typeof pkg==='string').map(pkg=>({package:pkg,name:names.get(pkg)||pkg})));setWarning(data.warning||'');setLoaded(true)
  }catch(error){if(active.current&&current.current===source&&request.current===version)setError(error instanceof Error?error.message:'读取应用列表失败')}
  finally{if(active.current&&current.current===source&&request.current===version)setLoading(false)}
 }
 const visible=apps.filter(app=>`${app.name} ${app.package}`.toLowerCase().includes(filter.trim().toLowerCase()))
 return <div className="device-app-picker">
  <div className="capture-packages-actions"><ActionButton icon="list" disabled={!serial||disabled||loading} onClick={()=>void load()}>{loading?'读取中…':'列出第三方应用'}</ActionButton></div>
  {error&&<IntegrationError retry={()=>void load()}>{error}</IntegrationError>}
  {warning&&<p className="field-hint" role="status">{warning}</p>}
  {loaded&&!apps.length&&<p className="field-hint" role="status">该设备未发现可采集的第三方应用。</p>}
  {apps.length>0&&<><div className="capture-package-filter"><Icon name="search" size={15}/><input aria-label="搜索应用名称或包名" disabled={disabled} value={filter} onChange={event=>setFilter(event.target.value)} placeholder="搜索应用名称或包名" onKeyDown={event=>{if(event.key==='Enter'){event.preventDefault();if(visible.length===1)onChange(visible[0].package)}}}/></div>
   <div className="capture-package-list" role="listbox" aria-label="第三方应用列表">{visible.length?visible.map(app=><button type="button" key={app.package} role="option" aria-label={app.name===app.package?app.package:`${app.name} ${app.package}`} disabled={disabled} aria-selected={value===app.package} className={`capture-package ${value===app.package?'selected':''}`} onClick={()=>onChange(app.package)}><span>{app.name!==app.package&&<strong>{app.name}</strong>}<code>{app.package}</code></span>{value===app.package&&<Icon name="check" size={15}/>}</button>):<span className="field-hint">没有匹配的应用名称或包名。</span>}</div>
  </>}
 </div>
}
