import {beijingTime} from './time'
import {Icon} from './Icon'
import type {RouteEdge,RouteNode} from './executionGraph'
import type {Task} from './types'

export const routeStates:Record<string,string>={completed:'已完成',running:'执行中',pending:'等待执行',queued:'排队中',paused:'已暂停',failed:'执行失败',blocked:'已阻塞',cancelled:'已取消',interrupted:'已中断',loaded:'已载入',unrecorded:'无执行记录'}
export const routeModules:Record<string,string>={validation:'专属动态验证',backend:'服务端',reverse:'客户端',both:'两端汇总'}

type Props={
 task:Task
 chosen:RouteNode
 nodes:RouteNode[]
 edges:RouteEdge[]
 onFocus:(id:string)=>void
 onClose:()=>void
 onEvidence:()=>void
}

export default function RouteInspector({task,chosen,nodes,edges,onFocus,onClose,onEvidence}:Props){
 const use=chosen.use
 const byID=new Map(nodes.map(node=>[node.id,node]))
 const parent=edges.find(edge=>edge.target===chosen.id)
 const children=edges.filter(edge=>edge.source===chosen.id&&edge.kind==='call')
 const related=(task.capability_uses||[]).filter(item=>item.node_id===chosen.id||(!item.node_id&&item.module===(chosen.module||(task.module==='both'?'':task.module))))
 const commands=use?.thread_id?(task.command_observations||[]).filter(command=>command.run_id===use.run_id&&command.thread_id===use.thread_id).slice(-6):[]
 const metadata=use?[
  ['运行',use.run_id],['线程',use.thread_id],['父线程',use.parent_thread_id],
  ['开始',use.created_at],['最近更新',use.updated_at],
 ]:[]
 return <aside className="route-inspector" data-route-control aria-label="节点详情">
  <header><span>节点详情</span><button type="button" className="route-icon-button" aria-label="关闭节点详情" onClick={onClose}><Icon name="close" size={15}/></button></header>
  <span className={`route-detail-status route-state-${chosen.status}`}>{routeStates[chosen.status]||chosen.status} · {routeModules[chosen.module||task.module]||'任务'}</span>
  <h3>{chosen.title}</h3>
  <p>{chosen.summary||'等待执行器产出。'}</p>
  {use&&<>
   <dl className="route-call-meta">{metadata.map(([label,value])=>value&&<div key={label}>
    <dt>{label}</dt><dd>{label==='开始'||label==='最近更新'?beijingTime(value,'full'):value}</dd>
   </div>)}</dl>
   {chosen.kind==='subagent'&&parent?.kind!=='call'&&<p className="route-muted">父线程未记录或调用方记录缺失，虚线仅表示归属。</p>}
   {chosen.kind==='skill'&&<p className="route-muted">已读取指令；载入记录不代表验证完成，未上报调用线程时只显示归属。</p>}
   {children.length>0&&<>
    <h4>直接调用的子 Agent · {children.length}</h4>
    <div className="route-dependency-list">{children.map(edge=><button type="button" key={edge.target} onClick={()=>onFocus(edge.target)}>
     {byID.get(edge.target)?.title}<span>{routeStates[byID.get(edge.target)?.status||'']}</span>
    </button>)}</div>
   </>}
   {use.thread_id&&<>
    <h4>此线程的命令</h4>
    {commands.length?<ol className="route-call-commands">{commands.map(command=><li key={command.id}>
     <code>{command.command}</code><small>{command.exit_code===null?'状态未知':`退出码 ${command.exit_code}`}</small>
    </li>)}</ol>:<p className="route-muted">暂无已记录命令。</p>}
    <p className="route-muted">显示最近 6 条已记录命令；完整操作见日志审计。</p>
   </>}
  </>}
  <h4>{use?(parent?.kind==='call'?'调用方（已记录父线程）':'阶段 / 运行归属'):'前置依赖'}</h4>
  {chosen.depends_on?.length?<div className="route-dependency-list">{chosen.depends_on.map(id=><button type="button" key={id} disabled={!byID.has(id)} onClick={()=>onFocus(id)}>
   <Icon name="link" size={12}/>{byID.get(id)?.title||id}
  </button>)}</div>:<p className="route-muted">{use?'暂无已记录关联':'路径起点'}</p>}
  {chosen.evidence_ids?.length>0&&<button type="button" className="button route-evidence" onClick={onEvidence}><Icon name="file" size={14}/>查看 {chosen.evidence_ids.length} 份证据</button>}
  {!use&&related.length>0&&<>
   <h4>关联阶段的 Agent / Skill</h4>
   <ul className="route-node-uses">{related.map(item=><li key={item.id}><span>{item.kind==='skill'?'Skill':'Agent'}</span>{item.name||item.capability_id}</li>)}</ul>
   <p className="route-muted">未绑定节点的记录按阶段展示，不等同于该节点的实际调用。</p>
  </>}
 </aside>
}
