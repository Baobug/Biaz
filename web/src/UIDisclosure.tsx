import {useEffect,useRef,useState,type ReactNode} from 'react'
import {Icon} from './Icon'

// Keep fields mounted so folding never discards edits. Native form validation
// opens the section before the browser focuses an invalid input.
export function UIDisclosure({title,description,meta,children,defaultOpen=false,attention=false,className='',heading=false}:{title:string;description?:string;meta?:ReactNode;children:ReactNode;defaultOpen?:boolean;attention?:boolean;className?:string;heading?:boolean}){
 const [open,setOpen]=useState(defaultOpen)
 const Title=heading?'h2':'strong'
 useEffect(()=>{if(attention)setOpen(true)},[attention])
 return <details className={`ui-disclosure ${className}`} open={open} onInvalidCapture={event=>{event.currentTarget.open=true;setOpen(true)}}>
  <summary onClick={event=>{event.preventDefault();setOpen(!open)}}><span><Title>{title}</Title>{description&&<small>{description}</small>}</span>{meta&&<span className="ui-disclosure-meta">{meta}</span>}<Icon name="chevron" size={15}/></summary>
  <div className="ui-disclosure-body">{children}</div>
 </details>
}

// Disclosure rather than an ARIA menu: every operation retains its normal
// button semantics, Tab navigation, loading state and original confirmation.
export function MoreActions({children,label='更多操作',disabled=false}:{children:ReactNode;label?:string;disabled?:boolean}){
 const [open,setOpen]=useState(false),ref=useRef<HTMLDivElement>(null),trigger=useRef<HTMLButtonElement>(null)
 useEffect(()=>{
  if(!open)return
  const outside=(event:PointerEvent)=>{if(!ref.current?.contains(event.target as Node))setOpen(false)}
  const focusOutside=(event:FocusEvent)=>{if(!ref.current?.contains(event.target as Node))setOpen(false)}
  const escape=(event:KeyboardEvent)=>{if(event.key==='Escape'){event.preventDefault();event.stopPropagation();setOpen(false);trigger.current?.focus()}}
  document.addEventListener('pointerdown',outside);document.addEventListener('focusin',focusOutside);document.addEventListener('keydown',escape,true)
  return()=>{document.removeEventListener('pointerdown',outside);document.removeEventListener('focusin',focusOutside);document.removeEventListener('keydown',escape,true)}
 },[open])
 return <div className="ui-more-actions" ref={ref}><button type="button" className="button" ref={trigger} disabled={disabled} aria-label={label} aria-expanded={open} onClick={()=>setOpen(!open)}>{label.split(' · ')[0]}<Icon name="chevron" size={13}/></button>{open&&<div className="ui-more-actions-content" role="group" aria-label={label} onClick={event=>{if((event.target as Element).closest('button,a')){trigger.current?.focus();setOpen(false)}}}>{children}</div>}</div>
}

export function ExpandableText({value,limit=180,label='查看完整内容'}:{value:string;limit?:number;label?:string}){
 const chars=Array.from(value)
 if(chars.length<=limit)return <p className="ui-long-text">{value}</p>
 return <div className="ui-long-text"><p>{chars.slice(0,limit).join('')}…</p><details><summary>{label}<Icon name="chevron" size={12}/></summary><p>{value}</p></details></div>
}
