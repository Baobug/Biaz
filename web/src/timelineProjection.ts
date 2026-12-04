import type {Activity} from './types'

export function taskDispatchRounds(events:Activity[],total=0){
 const rounds=new Map<string,number>()
 for(const event of events){
  if(event.kind==='scheduler'&&(event.dispatch_module||/^开始执行(?:客户端|服务端|服务端与客户端|动态验证)方向[，。]/.test(event.message))&&!rounds.has(event.id))rounds.set(event.id,rounds.size+1)
 }
 const offset=Math.max(0,total-rounds.size)
 if(offset)for(const [id,round] of rounds)rounds.set(id,round+offset)
 return rounds
}

export type TimelineRow={kind:'event';event:Activity}|{kind:'device';id:string;events:Activity[]}
export function groupTaskTimeline(events:Activity[]):TimelineRow[]{
 const rows:TimelineRow[]=[]
 for(const event of events){
  if(event.kind!=='device_capture'&&event.kind!=='https'){rows.push({kind:'event',event});continue}
  const previous=rows.at(-1)
  const last=previous?.kind==='device'?previous.events.at(-1):undefined
  const gap=last?Date.parse(event.created_at)-Date.parse(last.created_at):0
  const restart=event.kind==='device_capture'&&/准备 preparing；阶段 device_lease/.test(event.message)&&previous?.kind==='device'&&previous.events.some(e=>e.kind==='device_capture')
  if(previous?.kind==='device'&&!restart&&Number.isFinite(gap)&&gap<=60000){previous.events.push(event)}
  else rows.push({kind:'device',id:event.id,events:[event]})
 }
 return rows
}

const states:Record<string,string>={device_lease:'等待设备空闲',companion:'核对设备助手',restore:'恢复临时环境',root:'核对调试身份',apk:'核对安装包',https:'准备 HTTPS',vpn:'启用采集通道',capture:'等待采集就绪',ui:'核对界面能力',debugger_resource:'准备 Frida 资源',debugger:'核对 Frida',hook:'等待 Hook',ready:'准备完成'}
export function deviceTimelineSummary(events:Activity[]){
 const captures=events.filter(e=>e.kind==='device_capture'),last=captures.at(-1),message=last?.message||events.at(-1)?.message||''
 const stage=message.match(/阶段 ([^；。]+)/)?.[1]
 const problem=events.filter(e=>/设备采集 (?:blocked|interrupted|cleanup_failed)|(?:准备|恢复|被动 Hook|Frida) (?:blocked|failed|degraded|unsupported)|信任 (?:failed|unconfirmed)|应用 (?:blocked|app_rejected|partial)/.test(e.message))
 let title='设备环境状态更新'
 if(!captures.length)title=problem.length?'HTTPS 状态存在异常':'HTTPS 状态更新'
 else if(/设备采集 stopped|恢复 restored|准备 stopped/.test(message))title='设备会话已回收'
 else if(/准备 (?:blocked|degraded)|设备采集 (?:blocked|interrupted|cleanup_failed)/.test(message))title='设备环境需要处理'
 else if(/准备 ready/.test(message))title='设备环境准备完成'
 else if(/awaiting_consent/.test(message))title='设备环境等待授权'
 else title=stage?`设备准备 · ${states[stage]||stage}`:'设备环境准备中'
 return {title,problems:problem.length,detail:problem.at(-1)?.message.split('。').slice(1).join('。').trim()||''}
}
