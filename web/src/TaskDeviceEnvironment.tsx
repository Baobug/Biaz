import {beijingTime} from './time'
import {useEffect,useState} from 'react'
import {api} from './api'
import {Icon} from './Icon'
import {CardBadge,CardHeader} from './WorkbenchCards'
import type {Task} from './types'

const labels:Record<string,string>={ready:'已就绪',preparing:'准备中',awaiting_consent:'等待设备授权',interrupted:'已中断',stopped:'已停止',checking_tls:'验证证书中',awaiting_certificate:'等待证书准备',not_started:'未启用',starting:'连接中',restored:'已恢复',not_needed:'无需恢复',blocked:'条件阻塞',failed:'失败',cleanup_failed:'恢复未完成',root:'Root（实验室）',shell:'Shell',authorized:'已授权',manual_required:'需设备确认',running:'运行中',pending:'待准备',unsupported:'当前协议未适配',degraded:'已准备，存在覆盖缺口'}
const stages:Record<string,string>={device_lease:'等待设备空闲',companion:'核对设备助手',restore:'恢复上次临时环境',root:'核对调试身份',apk:'核对并安装 APK',https:'准备 CA 与首次 HTTPS 预检',vpn:'启用任务采集通道',capture:'等待 VPN 与 TLS 就绪',ui:'核对界面控制能力',debugger_resource:'准备 Frida 资源（首次可能需要下载）',debugger:'部署并验证 Frida',hook:'等待被动 Hook 回执',ready:'准备完成'}
function tone(value?:string){return !value?'neutral':['blocked','failed','cleanup_failed','interrupted'].includes(value)?'issue':['ready','running','authorized'].includes(value)?'ready':['preparing','starting','pending','awaiting_consent','checking_tls','manual_required','unsupported'].includes(value)?'pending':'neutral'}
export default function TaskDeviceEnvironment({task}:{task:Task}){
 const [busy,setBusy]=useState(false),[message,setMessage]=useState('')
 const device=task.device_capture
 const [now,setNow]=useState(Date.now)
 const ticking=!!device?.preparation_started_at&&!device.preparation_ended_at
 useEffect(()=>{if(!ticking)return;setNow(Date.now());const timer=setInterval(()=>setNow(Date.now()),1000);return()=>clearInterval(timer)},[ticking,device?.preparation_started_at])
 if(!device)return null
 const started=Date.parse(device.preparation_started_at||''),ended=device.preparation_ended_at?Date.parse(device.preparation_ended_at):now
 const seconds=Number.isFinite(started)&&Number.isFinite(ended)?Math.max(0,Math.floor((ended-started)/1000)):undefined
 const activeLogin=['preparing','awaiting_login','confirming'].includes(task.login_preparation?.status||'')
 const traffic=`?project=${encodeURIComponent(task.project_id)}&task=${encodeURIComponent(task.id)}#traffic`
 const hookLabel=device.hook==='blocked'?(device.hook_error?.startsWith('已就绪后观察中断')?'已就绪后中断':/failed to attach: process not found/i.test(device.hook_error||'')?'未附加：未找到目标进程':/Frida 观察进程已退出/.test(device.hook_error||'')?'观察进程已退出':'不可用：观察覆盖有限'):undefined
 const fridaLabel=device.debugger==='starting'&&device.preparation_ended_at?'就绪状态未确认':undefined
 const facts=[['图形界面',device.ui],['采集通道',device.status],['被动 Hook 会话',device.hook,hookLabel],['Frida 服务',device.debugger,fridaLabel],['VPN 授权',device.vpn],['目标 App',device.app]]
 const needsRestore=device.cleanup==='failed'||(device.cleanup==='pending'&&!activeLogin&&!['running','queued'].includes(task.status))
 const issues=[device.ui_error,device.error,device.debug_error,device.hook_error].filter(Boolean)
 const endedSession=device.preparation==='stopped'||device.status==='stopped'
 async function restore(){setBusy(true);setMessage('');try{await api(`/api/devices/${encodeURIComponent(task.device_serial||'')}/restore-traffic`,{});setMessage('任务环境已恢复，状态将随任务刷新。')}catch(e){setMessage(e instanceof Error?e.message:'恢复失败')}finally{setBusy(false)}}
 return <section className="audit-environment task-device-card workbench-card" aria-label="任务设备环境">
  <CardHeader icon="activity" title="设备流量与动态调试" description={[device.package||'等待任务设备准备',task.device_serial].filter(Boolean).join(' · ')} badge={(device.preparation||endedSession)?<CardBadge tone={tone(device.preparation)}>{endedSession?'会话已结束':labels[device.preparation||device.status]||device.preparation||device.status}</CardBadge>:undefined}/>
  {device.preparation_stage&&<p className="device-preparation-progress" role="status">{stages[device.preparation_stage]||device.preparation_stage}{seconds!==undefined?` · ${device.preparation_ended_at?'准备用时':'已等待'} ${seconds} 秒`:''}</p>}
  <dl className="device-status-grid">{facts.filter(([,value])=>!!value).map(([label,value,display])=><div key={label}><dt>{label}</dt><dd className={`device-value ${tone(value)}`}>{display||(value==='not_requested'&&device.purpose==='login'?'登录阶段未请求':labels[value!]||value)}</dd></div>)}</dl>
  <div className="device-card-meta">{device.root&&<span>调试身份：{labels[device.root]||device.root}</span>}<span>环境恢复：{device.cleanup==='pending'?'会话结束后恢复':labels[device.cleanup]||device.cleanup}</span><span>{device.packets} 包 · 丢弃 {device.dropped}</span></div>
  {device.purpose==='login'&&<p className="field-hint">当前为人工登录准备。Frida 和被动 Hook 在正式测试时自动准备，不阻塞登录。</p>}
  <div className="device-card-toolbar"><a className="button" href={traffic}>查看流量<Icon name="arrow" size={14}/></a><a className="button secondary" href="/#devices">管理设备环境</a>{needsRestore&&<button className="button" disabled={busy} onClick={()=>void restore()}>{busy?'正在恢复…':'恢复任务环境'}</button>}</div>
  <details className={`device-card-details ${issues.length?'has-issues':''}`}><summary><Icon name={issues.length?'info':'settings'} size={14}/>{issues.length?`${endedSession?'上次会话':'能力'}异常 · ${new Set(issues).size} 项`:'环境详情与采集说明'}<Icon name="chevron" size={13}/></summary><div>
   {(device.ui_observations||device.ui_actions||device.ui_completed)?<p className="field-hint">本阶段界面观察 {device.ui_observations||0} 次 · 动作尝试 {device.ui_actions||0} 次 · 已确认 {device.ui_completed||0} 次</p>:null}
   {device.ui_error&&<p className="audit-gap">图形界面：{device.ui_error}</p>}
   {device.debugger_checked_at&&<p className="field-hint">Frida 协议自检：{beijingTime(device.debugger_checked_at,'full')}；Hook 就绪另行确认。</p>}
   {device.debugger_address&&<p><small>任务调试连接</small><code>frida -H {device.debugger_address}</code></p>}
   {device.error&&<p className="audit-gap">{device.error}</p>}{device.debug_error&&<p className="audit-gap">动态调试：{device.debug_error}</p>}{device.hook_error&&<p className="audit-gap">Hook：{device.hook_error}</p>}
   <p className="field-hint">CA、代理与抓包基础环境在设备管理页配置。任务借用设备启用采集，结束时释放会话；目标 App 与测试数据保留。测试模拟器可自动准备 VPN 授权，真实设备可能需要确认。Frida 属于实验室能力，未适配协议、丢包和未就绪能力仍属于覆盖缺口。</p>
  </div></details>
  {message&&<p role="status">{message}</p>}
 </section>
}
