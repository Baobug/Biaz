import { useEffect, useRef, type ButtonHTMLAttributes, type KeyboardEvent as ReactKeyboardEvent, type ReactNode } from 'react'
import { Icon } from './Icon'

export function navigateTabs(event:ReactKeyboardEvent<HTMLButtonElement>){
 const tabs=Array.from(event.currentTarget.parentElement?.querySelectorAll<HTMLButtonElement>('[role="tab"]:not(:disabled)')||[])
 const current=tabs.indexOf(event.currentTarget)
 if(current<0||!tabs.length)return
 const next=event.key==='ArrowRight'?(current+1)%tabs.length:event.key==='ArrowLeft'?(current+tabs.length-1)%tabs.length:event.key==='Home'?0:event.key==='End'?tabs.length-1:-1
 if(next<0)return;event.preventDefault();tabs[next].click();tabs[next].focus()
}

export function ActionButton({ icon, children, className = '', ...props }: ButtonHTMLAttributes<HTMLButtonElement> & { icon?: string }) {
  return <button type="button" className={`button ${className}`} {...props}>{icon && <Icon name={icon} size={17}/>} {children}</button>
}
export function IntegrationHeading({ eyebrow, title, description, action }: { eyebrow: string; title: string; description: string; action?: ReactNode }) {
  return <div className="page-heading"><div><div className="eyebrow">{eyebrow}</div><h1>{title}</h1><p>{description}</p></div>{action&&<div className="page-actions">{action}</div>}</div>
}
export function IntegrationPanel({ title, subtitle, action, children }: { title: string; subtitle?: string; action?: ReactNode; children: ReactNode }) {
  return <section className="panel"><div className="panel-heading"><div><h2>{title}</h2>{subtitle && <p>{subtitle}</p>}</div>{action&&<div className="panel-actions" role="group" aria-label={`${title}操作`}>{action}</div>}</div>{children}</section>
}
export function IntegrationEmpty({ icon, title, children }: { icon: string; title: string; children: ReactNode }) {
  return <div className="empty"><div className="empty-icon"><Icon name={icon} size={27}/></div><h3>{title}</h3><p>{children}</p></div>
}
export function IntegrationError({ children, retry }: { children: ReactNode; retry?: () => void }) {
  return <div className="integration-error" role="alert"><Icon name="info" size={18}/><span>{children}</span>{retry && <ActionButton icon="refresh" onClick={retry}>重试</ActionButton>}</div>
}
export function IntegrationLoading({ children }: { children: ReactNode }) {
  return <div className="integration-loading" role="status"><span className="loader small-loader"/>{children}</div>
}
export function ConfirmDeviceDialog({ title, children, label, busy, onCancel, onConfirm }: { title: string; children: ReactNode; label: string; busy: boolean; onCancel: () => void; onConfirm: () => void }) {
  const ref = useRef<HTMLDivElement>(null)
  const callbacks = useRef({ onCancel, busy })
  callbacks.current = { onCancel, busy }
  useEffect(() => {
    const before = document.activeElement as HTMLElement
    const previousOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    ref.current?.querySelector<HTMLButtonElement>('button')?.focus()
    const keydown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !callbacks.current.busy) callbacks.current.onCancel()
      const buttons = ref.current?.querySelectorAll<HTMLButtonElement>('button:not(:disabled)')
      if (event.key !== 'Tab' || !buttons?.length) return
      if (event.shiftKey && document.activeElement === buttons[0]) { event.preventDefault(); buttons[buttons.length - 1].focus() }
      else if (!event.shiftKey && document.activeElement === buttons[buttons.length - 1]) { event.preventDefault(); buttons[0].focus() }
    }
    document.addEventListener('keydown', keydown)
    return () => { document.removeEventListener('keydown', keydown); document.body.style.overflow = previousOverflow; before?.focus() }
  }, [])
  return <div className="modal-backdrop"><div ref={ref} className="modal device-confirm" role="dialog" aria-modal="true" aria-labelledby="device-confirm-title" aria-describedby="device-confirm-description"><div className="modal-header"><h2 id="device-confirm-title">{title}</h2></div><div id="device-confirm-description" className="device-confirm-body">{children}</div><div className="modal-footer"><ActionButton disabled={busy} onClick={onCancel}>取消</ActionButton><ActionButton className="primary" icon={busy ? 'clock' : 'check'} disabled={busy} onClick={onConfirm}>{busy ? '处理中…' : label}</ActionButton></div></div></div>
}
