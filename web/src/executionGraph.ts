import type {CapabilityUse,Task,TaskNode} from './types'

export type RouteNode=Omit<TaskNode,'module'>&{module?:string;use?:CapabilityUse}
export type RouteEdge={source:string;target:string;kind:'dependency'|'call'|'association'}
export const callNodeID=(id:string)=>`call:${id}`

// Use IDs belong to an invocation, not a role: retries and repeated roles stay
// distinct. Thread IDs are scoped to a run because resumed runs reuse threads.
export function executionGraph(task:Task,details=true){
 const nodes:RouteNode[]=[...(task.nodes||[])],edges:RouteEdge[]=[]
 const ids=new Set(nodes.map(n=>n.id))
 for(const node of nodes)for(const source of node.depends_on||[])if(ids.has(source))edges.push({source,target:node.id,kind:'dependency'})
 if(!details)return{nodes,edges}
 const uses=task.capability_uses||[],threads=new Map<string,CapabilityUse>(),roots=new Map<string,CapabilityUse>()
 const threadKey=(use:CapabilityUse,thread=use.thread_id)=>JSON.stringify([use.run_id,thread])
 for(const use of uses){
  if(use.kind!=='agent'&&use.kind!=='skill')continue
  if(use.kind==='agent'&&use.thread_id)threads.set(threadKey(use),use)
  if(use.kind==='agent'&&use.source!=='native_agent')roots.set(use.run_id,use)
  nodes.push({id:callNodeID(use.id),title:use.name||use.capability_id||'未命名调用',kind:use.kind==='skill'?'skill':use.source==='native_agent'?'subagent':'agent',module:use.module,status:use.status,summary:use.detail||'',depends_on:[],evidence_ids:[],use})
 }
 const byID=new Map(nodes.map(n=>[n.id,n]))
 for(const node of nodes){
  const use=node.use;if(!use)continue
  let source:string|undefined,kind:RouteEdge['kind']='association'
  if(use.kind==='agent'&&use.parent_thread_id){
   const parent=threads.get(threadKey(use,use.parent_thread_id))
   if(parent&&parent.id!==use.id){source=callNodeID(parent.id);kind='call'}
  }
  // Older records have no caller. A dashed run/phase association must never
  // masquerade as an observed parent-child call.
  if(!source&&use.node_id&&ids.has(use.node_id))source=use.node_id
  if(!source){const root=roots.get(use.run_id);if(root&&root.id!==use.id)source=callNodeID(root.id)}
  if(!source){const stage=(task.nodes||[]).find(n=>(n.module||task.module)===use.module);source=stage?.id}
  if(source&&byID.has(source)&&source!==node.id){node.depends_on=[source];edges.push({source,target:node.id,kind})}
 }
 return{nodes,edges}
}
