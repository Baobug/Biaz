export const BEIJING_TIME_ZONE='Asia/Shanghai'
export function beijingTime(value:string|number|Date|undefined|null,mode:'full'|'time'|'date'|'short'='full'){
 if(value===undefined||value===null||value==='')return '—'
 const date=value instanceof Date?value:new Date(value)
 if(Number.isNaN(date.getTime()))return '—'
 const options:Intl.DateTimeFormatOptions={timeZone:BEIJING_TIME_ZONE,hourCycle:'h23'}
 if(mode!=='time')Object.assign(options,{...(mode!=='short'?{year:'numeric'}:{}),month:'2-digit',day:'2-digit'})
 if(mode!=='date')Object.assign(options,{hour:'2-digit',minute:'2-digit',...(mode!=='short'?{second:'2-digit'}:{})})
 return new Intl.DateTimeFormat('zh-CN',options).format(date)
}
