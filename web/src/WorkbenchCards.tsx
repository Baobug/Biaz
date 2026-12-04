import {useState,type ReactNode} from 'react'
import {Icon} from './Icon'
import './workbench-cards.css'

export function CardBadge({children,tone='neutral'}:{children:ReactNode;tone?:string}){
 return <span className={`card-badge tone-${tone}`}>{children}</span>
}
export function CardHeader({icon,title,description,badge}:{icon:string;title:string;description?:string;badge?:ReactNode}){
 return <header className="workbench-card-header"><span className="workbench-card-icon"><Icon name={icon} size={19}/></span><div><h3>{title}</h3>{description&&<p>{description}</p>}</div>{badge}</header>
}
export function CardDetails({label,children}:{label:string;children:ReactNode}){
 const [open,setOpen]=useState(false)
 return <details className="workbench-card-details" onToggle={e=>setOpen(e.currentTarget.open)}><summary>{label}<Icon name="chevron" size={14}/></summary>{open&&<div className="workbench-card-details-body">{children}</div>}</details>
}
