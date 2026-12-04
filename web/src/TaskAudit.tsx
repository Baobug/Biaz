import {beijingTime} from './time'
import type {Task} from './types'
import './task-audit.css'
import TaskDeviceEnvironment from './TaskDeviceEnvironment'
import TaskHTTPS from './TaskHTTPS'
import TaskValidation from './TaskValidation'
const categories=[['authentication','认证'],['session','会话'],['authorization','授权'],['injection','注入'],['sensitive_data','敏感信息'],['file_handling','文件处理'],['business_logic','业务逻辑']]
const states:Record<string,string>={pending:'待处理',queued:'已入队',running:'验证中',completed:'已结束',blocked:'条件阻塞',failed:'执行失败',cancelled:'已取消',ready:'已就绪',preparing:'准备中',awaiting_consent:'等待设备授权',interrupted:'已中断',stopped:'已停止',checking_tls:'验证证书中',awaiting_certificate:'等待证书准备',not_started:'未启用',starting:'连接中',restored:'已恢复',not_needed:'无需恢复',reproduced:'已复现 · 待复核',not_reproduced:'未复现',unverified:'仍待验证',tested:'已执行',not_tested:'未测试',not_applicable:'不适用'}
export default function TaskAudit({task}:{task:Task}){
 const device=task.device_capture,validation=task.validation,features=task.features||[]
 if(!validation&&!device&&!features.length&&!task.https_mode)return null
 const traffic=`?project=${encodeURIComponent(task.project_id)}&task=${encodeURIComponent(task.id)}#traffic`
 function reference(ref:string,attemptRun?:string){if(ref.startsWith("ui_action_")||ref.startsWith("ui_snapshot_"))return <a key={ref} href={`/api/tasks/${encodeURIComponent(task.id)}/ui-evidence/${encodeURIComponent(ref)}?view=image`} target="_blank" rel="noreferrer" title={ref}>界面证据 · {ref}</a>;const command=task.command_observations?.find(c=>c.id===ref);return command?<details key={ref} className="audit-command"><summary>命令观察{attemptRun && command.run_id!==attemptRun ? ' · 跨运行引用' : ''}</summary><code>{command.command}</code><pre>{command.output}</pre><small>来源运行：{command.run_id} · exit: {command.exit_code??'未知'} · {beijingTime(command.created_at)}</small></details>:!ref.startsWith('flow_')?<code key={ref}>{task.evidence?.find(item=>item.id===ref)?.title||ref}</code>:<a key={ref} href={traffic.replace('#traffic',`&flow=${encodeURIComponent(ref)}#traffic`)} title={ref}>{ref}</a>}
 return <section className="audit-workspace" aria-label="业务审查与动态验证">

  {task.ended_at&&<a className="button" href={`/api/tasks/${encodeURIComponent(task.id)}/closure`} download>下载结束快照</a>}
  <TaskDeviceEnvironment task={task}/>
  <TaskHTTPS task={task}/>
  {<div className="panel audit-features"><header><div><span className="eyebrow">FUNCTION COVERAGE</span><h2>业务功能审查</h2></div><span className="type-tag">{features.length} 个功能点</span></header>{!features.length?<p className="muted">任务执行时按操作入口、身份、接口和业务对象登记覆盖；尚未登记的功能不计作已测试。</p>:<div className="audit-table-scroll"><table><thead><tr><th>功能 / 身份 / 对象</th>{categories.map(([key,label])=><th key={key}>{label}</th>)}</tr></thead><tbody>{features.map(f=><tr key={f.id}><th scope="row"><strong>{f.name}</strong><small>{f.action||'操作入口未记录'} · {f.identity||'身份未知'} · {f.object||'对象未知'}</small><code>{f.endpoint||'接口尚未定位'}</code></th>{categories.map(([key])=>{const check=(f.checks||[]).find(c=>c.category===key);return <td key={key}><details><summary className={`audit-state state-${check?.status||'not_tested'}`}>{states[check?.status||'not_tested']}</summary><p>{check?.detail||'尚未记录该项检查'}</p>{(check?.evidence_ids||[]).map(ref=>reference(ref))}</details></td>})}</tr>)}</tbody></table></div>}<small>已执行表示有实际观察记录，不等于安全或漏洞成立。结论仍以证据复核为准。</small></div>}
  <TaskValidation key={task.id} task={task} reference={reference}/>
 </section>
}
