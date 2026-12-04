import type {DefaultsStatus,DefaultsSyncResult} from './RuntimeSettings'
export type DefaultsProgress={phase:'scanning'|'checked'|'installing'|'complete'|'failed';message:string;completed:number;total:number;key?:string;action?:string;tool_id?:string;tool_state?:'installing'|'installed'|'failed'|'skipped';at?:string;missing?:DefaultsStatus['items'];missing_tools?:{id:string;name:string;available:boolean;diagnostic?:string}[]|null;result?:DefaultsSyncResult}
export async function detectDefaultsProgress(onProgress:(event:DefaultsProgress)=>void,signal?:AbortSignal):Promise<DefaultsSyncResult>{
 const response=await fetch('/api/runtime/defaults/detect',{method:'POST',headers:{'Content-Type':'application/json','Accept':'text/event-stream'},body:'{}',signal})
 if(!response.ok){let message=`检测失败（${response.status}）`;try{message=(await response.json()).error||message}catch{}throw new Error(message)}
 if(!response.headers?.get?.('content-type')?.includes('text/event-stream')){
  const result=await response.json() as DefaultsSyncResult
  onProgress({phase:'complete',message:'检测安装已完成。',completed:result.status.items.length,total:result.status.items.length,result})
  return result
 }
 if(!response.body)throw new Error('检测连接没有返回进度数据')
 const reader=response.body.getReader(),decoder=new TextDecoder();let pending='',result:DefaultsSyncResult|undefined
 function consume(frame:string){const data=frame.split('\n').filter(line=>line.startsWith('data:')).map(line=>line.slice(5).trimStart()).join('\n');if(!data)return;const event=JSON.parse(data) as DefaultsProgress;onProgress(event);if(event.phase==='failed')throw new Error(event.message);if(event.result)result=event.result}
 try{for(;;){const {done,value}=await reader.read();pending+=decoder.decode(value,{stream:!done}).replace(/\r\n/g,'\n');let end;while((end=pending.indexOf('\n\n'))>=0){consume(pending.slice(0,end));pending=pending.slice(end+2)}if(pending.length>2*1024*1024)throw new Error('检测进度帧过大');if(done){if(pending.trim())consume(pending);break}}}finally{await reader.cancel().catch(()=>{});reader.releaseLock()}
 if(!result)throw new Error('检测连接中断，尚未确认安装结果；可以重新检测')
 return result
}
