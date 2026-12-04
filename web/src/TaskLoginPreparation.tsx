import type {Task} from './types'
import {CardBadge,CardDetails} from './WorkbenchCards'

const labels:Record<string,string>={not_requested:'尚未准备',preparing:'正在安装并准备采集',awaiting_login:'等待你在设备上登录',confirming:'正在保存观察并恢复环境',ready:'已确认人工登录',failed:'准备失败',interrupted:'准备已中断'}
export default function TaskLoginPreparation({task,busy,onMutate}:{task:Task;busy:boolean;onMutate:(path:string,body:unknown,message:string)=>Promise<unknown>}){
 if(task.mode!=='native')return null
 const login=task.login_preparation,mode=login?.mode||'unspecified',editable=!['running','queued','completed','deleting'].includes(task.status)
 const active=['preparing','awaiting_login','confirming'].includes(login?.status||'')
 const prefix=`/api/tasks/${encodeURIComponent(task.id)}/login`
 const tone=login?.status==='ready'?'ready':login?.status==='failed'?'issue':active?'pending':'neutral'
 return <section className="task-login-section" aria-label="安装与人工登录">
  <header className="task-utility-heading"><div><h3>安装与人工登录</h3>{task.device_serial&&<p>{task.device_serial}</p>}</div><CardBadge tone={tone}>{mode==='install'?(labels[login?.status||'']||'等待准备'):'未提供登录态'}</CardBadge></header>
  {editable&&<label>任务开始前是否安装 APK 并人工登录<select aria-label="安装与登录选择" value={mode} disabled={busy||active} onChange={event=>void onMutate(prefix,{mode:event.target.value},'登录准备选项已保存')}><option value="unspecified" disabled>历史任务尚未选择</option><option value="skip">否，不预先安装、不准备登录态</option><option value="install">是，安装并打开 App，由我登录</option></select></label>}
  {mode==='install'?<>
   <p className="task-utility-description">{login?.status==='ready'?'人工登录已确认，准备信息供本任务使用。':login?.status==='awaiting_login'?'请在测试设备上登录自有账号，完成后在此确认。':login?.status==='preparing'?'正在安装并打开 App，请等待设备准备。':'启动前安装并打开 App，由你完成登录。'}</p>
   <div className="login-section-actions">
   {editable&&!active&&login?.status!=='ready'&&<button className="button primary" disabled={busy} onClick={()=>void onMutate(`${prefix}/prepare`,{},'正在安装并打开 App，请等待设备准备')}>安装并打开 App</button>}
   {editable&&login?.status==='awaiting_login'&&<button className="button primary" disabled={busy} onClick={()=>void onMutate(`${prefix}/confirm`,{},'已确认人工登录，任务现在可以启动')}>我已登录，保存登录准备</button>}
   {editable&&active&&<button className="button" disabled={busy} onClick={()=>void onMutate(prefix,{mode:'skip'},'已停止登录准备并恢复临时环境')}>取消登录准备</button>}
   </div>
   {!!login?.credential_ids?.length&&<p className="field-hint">已保存 {login.credential_ids.length} 条加密会话观察，按情报 ID 提供给 AI。</p>}
   {login?.status==='ready'&&!login.credential_ids?.length&&<p className="field-hint">你已确认登录；尚未观察到会话凭据。AI 会明确区分这两种状态。</p>}
  </>:<p className="task-utility-description">{mode==='skip'?'不进行首次安装或登录准备；设备已有同包 App 时，仍以样本库版本为准。':'历史任务尚未声明安装与登录选项。'}</p>}
  {login?.error&&<p role="alert" className="field-error">{login.error}</p>}
  <CardDetails label="登录准备说明"><p>任务在人工确认前不会开始。来自本 App 流量的 Cookie、Session 或 Token 会加密保存到情报库，账号有效性由后续只读验证确认。</p><p>“未提供登录态”不等于已经验证设备处于退出登录状态。</p></CardDetails>
 </section>
}
