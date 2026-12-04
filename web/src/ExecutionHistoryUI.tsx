import {useState,type ReactNode} from 'react'
import {Icon} from './Icon'
import {historyTone,phaseNames,type HistoryFilter} from './executionHistory'
import './execution-history.css'

export function HistoryStatus({status,label}:{status:string;label?:string}){
 return <span className={`history-status history-tone-${historyTone(status)}`}><i aria-hidden="true"/>{label||phaseNames[status]||status}</span>
}
export function HistoryHeading({icon,title,description,count,action}:{icon:string;title:string;description:string;count?:string;action?:ReactNode}){
 return <header className="history-section-heading"><span className="history-section-icon"><Icon name={icon} size={18}/></span><div><h3>{title}{count&&<span className="history-count">{count}</span>}</h3><p>{description}</p></div>{action}</header>
}
export function HistoryFilters({value,onChange,counts,label}:{value:HistoryFilter;onChange:(value:HistoryFilter)=>void;counts:Record<HistoryFilter,number>;label:string}){
 return <div className="history-filters" role="group" aria-label={label}>{([['all','全部'],['active','进行中'],['attention','需关注']] as const).map(([key,title])=><button type="button" key={key} aria-pressed={value===key} onClick={()=>onChange(key)}>{title}<span>{counts[key]}</span></button>)}</div>
}
export function HistoryPager({page,pages,total,onChange,label}:{page:number;pages:number;total:number;onChange:(page:number)=>void;label:string}){
 if(pages<2)return null
 return <nav className="history-pagination" aria-label={label}><span>{total} 条 · 第 {page} / {pages} 页</span><div><button type="button" className="icon-button" aria-label={`${label}上一页`} disabled={page===1} onClick={()=>onChange(page-1)}><Icon name="chevron" className="history-previous" size={15}/></button><button type="button" className="icon-button" aria-label={`${label}下一页`} disabled={page===pages} onClick={()=>onChange(page+1)}><Icon name="chevron" size={15}/></button></div></nav>
}
export function HistoryDisclosure({title,meta,children,className=''}:{title:string;meta?:string;children:ReactNode|(()=>ReactNode);className?:string}){
 const [open,setOpen]=useState(false)
 return <details className={`history-disclosure ${className}`} open={open}><summary onClick={e=>{e.preventDefault();setOpen(!open)}}>{title}{meta&&<span>{meta}</span>}<Icon name="chevron" size={13}/></summary>{open&&(typeof children==='function'?children():children)}</details>
}
