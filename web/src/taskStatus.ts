import type {Task} from './types'

export function taskHasValidationGaps(task:Task){
 if(task.goal_review?.status==='achieved')return false
 return task.validation?.status==='blocked'||task.validation?.candidates?.some(c=>['blocked','unverified','needs_evidence'].includes(c.status))||task.nodes?.some(n=>n.kind==='dynamic'&&n.summary?.startsWith('blocked'))
}
export function taskDisplayStatus(task:Task){
 if(task.api_discovery && task.status==='draft'){
  const labels:Record<string,string>={idle:'待采集',preparing:'准备采集',observing:'采集中',stopping:'正在结束采集',completed:'采集已结束',interrupted:'采集中断',failed:'采集失败'}
  return labels[task.api_discovery.status||'idle']||'待采集'
 }
 if(task.status==='completed'&&task.goal_review?.closed_no_work)return 'completed'
 return task.status==='completed'&&taskHasValidationGaps(task)?'blocked':task.status
}
