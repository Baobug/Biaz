export type QueueEntry = {
 id:string; project_id:string; task_id:string; status:string; project_name:string; task_name:string; device_serial?:string
 scheduling?:{plan_id:string;mode:string;stage:number};execution_active?:boolean
 task_summary?:{status:string;goal:string;summary:string;updated_at:string;completed_nodes:number;total_nodes:number;findings:number}
 modules:{module:string;status:string}[]
}
export type QueueState={revision:number;running:QueueEntry[];waiting:QueueEntry[];available:QueueEntry[];scheduling_supported?:boolean;layout_supported?:boolean;dispatch_paused?:boolean}
export type QueueDrop={kind:'insert';index:number}|{kind:'merge';taskId:string}|{kind:'shelf'}
export const emptyQueue:QueueState={revision:0,running:[],waiting:[],available:[]}
export const moduleName=(module:string)=>module==='validation'?'动态验证':module==='backend'?'服务端':'客户端'

export function queueStages(entries:QueueEntry[]):string[][]{
 const stages:string[][]=[],groups=new Map<string,number>()
 for(const entry of entries){
  const key=entry.scheduling?`${entry.scheduling.plan_id}/${entry.scheduling.stage}`:entry.task_id
  let index=groups.get(key)
  if(index===undefined){index=stages.length;groups.set(key,index);stages.push([])}
  stages[index].push(entry.task_id)
 }
 return stages
}

export function moveQueueTasks(stages:string[][],ids:string[],target:QueueDrop):string[][]{
 const moving=new Set(ids)
 if(target.kind==='merge'&&moving.has(target.taskId))return stages
 const remaining=stages.map(stage=>stage.filter(id=>!moving.has(id)))
 const next=remaining.filter(stage=>stage.length).map(stage=>[...stage])
 if(target.kind==='shelf')return next
 if(target.kind==='merge'){
  const index=next.findIndex(stage=>stage.includes(target.taskId))
  if(index<0)next.push([target.taskId,...ids]);else next[index].push(...ids)
 }else{
  const removedBefore=remaining.slice(0,target.index).filter(stage=>!stage.length).length
  next.splice(Math.max(0,Math.min(next.length,target.index-removedBefore)),0,[...ids])
 }
 return next
}

export function queueDeviceConflict(stages:string[][],entries:Map<string,QueueEntry>):string{
 for(const stage of stages){
  const devices=new Map<string,string>()
  for(const id of stage){
   const entry=entries.get(id)
   if(!entry)return '任务状态已变化，请刷新队列后重试。'
   if(!entry.device_serial)continue
   const previous=devices.get(entry.device_serial)
   if(previous)return `${previous} 与 ${entry.task_name} 使用同一设备 ${entry.device_serial}，不能放入同一个并行组。`
   devices.set(entry.device_serial,entry.task_name)
  }
 }
 return ''
}
