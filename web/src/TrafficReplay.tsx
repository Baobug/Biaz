import { useEffect, useRef, useState } from 'react'
import FormDialog from './FormDialog'
import { ActionButton, IntegrationError } from './IntegrationUI'
import { headerLines, encodeBody, packetView, requestBodyDraft } from './TrafficPacket'
import type { TrafficDetail } from './TrafficPage'
import './traffic-replay.css'

export default function TrafficReplay({detail,onClose,onReplayed}:{detail:TrafficDetail;onClose:()=>void;onReplayed?:(detail:TrafficDetail)=>void}){
 const initial=requestBodyDraft(detail)
 const [method,setMethod]=useState(detail.method),[url,setURL]=useState(detail.url),[headers,setHeaders]=useState(headerLines(detail.request.headers)),[body,setBody]=useState(initial.value),[format,setFormat]=useState(initial.format)
 const [busy,setBusy]=useState(false),[error,setError]=useState(''),[result,setResult]=useState<TrafficDetail|null>(null)
 const controller=useRef<AbortController|null>(null)
 useEffect(()=>()=>controller.current?.abort(),[])
 async function send(){
  if(controller.current)return
  setError('');setResult(null)
  let body64:string;const values:Record<string,string[]>={}
  try{
   body64=format==='base64'?body.replace(/\s/g,''):encodeBody(body)
   if(format==='base64')atob(body64)
   for(const line of headers.split(/\r?\n/)){if(!line.trim())continue;const index=line.indexOf(':');if(index<1||/^[ \t]/.test(line))throw Error('Header 格式应为 名称: 值，不支持折行');const key=line.slice(0,index).trim(),value=line.slice(index+1).trim();values[key]=[...(values[key]||[]),value]}
  }catch(reason){setError(reason instanceof Error?reason.message:'正文 Base64 格式无效');return}
  const request=new AbortController();controller.current=request;setBusy(true)
  try{
   const response=await fetch(`/api/traffic/${encodeURIComponent(detail.id)}/replay`,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({project_id:detail.project_id,task_id:detail.task_id,method,url,headers:values,body_base64:body64}),signal:request.signal})
   const data=await response.json();if(!response.ok)throw Error(data.error||`重放失败（${response.status}）`)
   if(!request.signal.aborted){setResult(data);onReplayed?.(data)}
  }catch(reason){if(!request.signal.aborted)setError(reason instanceof Error?reason.message:'重放失败')}
  finally{if(!request.signal.aborted){controller.current=null;setBusy(false)}}
 }
 return <div className="traffic-replay-dialog"><FormDialog title="重放 HTTP 请求" description="向目标实际发送一次请求，结果另存为新流量，保留与原始报文的关联。" busy={busy} onClose={onClose}>
  <div className="modal-fields traffic-replay-fields">
   <div className="traffic-replay-target"><label>方法<select aria-label="重放方法" disabled={busy} value={method} onChange={e=>{setMethod(e.target.value);setResult(null)}}>{['GET','POST','PUT','PATCH','DELETE','HEAD','OPTIONS','TRACE'].map(value=><option key={value}>{value}</option>)}</select></label><label>请求 URL<input aria-label="重放 URL" disabled={busy} type="url" value={url} onChange={e=>{setURL(e.target.value);setResult(null)}}/></label></div>
   <label>请求 Headers<textarea aria-label="重放 Headers" className="runtime-code" rows={5} spellCheck={false} disabled={busy} value={headers} onChange={e=>{setHeaders(e.target.value);setResult(null)}}/></label>
   <div className="traffic-replay-body-heading"><span>请求正文</span><label>正文编码<select aria-label="重放正文编码" disabled={busy} value={format} onChange={e=>{try{const next=e.target.value;setBody(next==='base64'?encodeBody(body):new TextDecoder('utf-8',{fatal:true}).decode(Uint8Array.from(atob(body.replace(/\s/g,'')),c=>c.charCodeAt(0))));setFormat(next);setError('')}catch{setError('该正文不能无损转换为 UTF-8，请保留 Base64。')}}}><option value="utf8">UTF-8</option><option value="base64">Base64</option></select></label></div>
   <textarea aria-label="重放正文" className="runtime-code" rows={6} spellCheck={false} disabled={busy} value={body} onChange={e=>{setBody(e.target.value);setResult(null)}}/>
   <p className="field-hint">不自动跟随重定向；沿用任务的联网、项目范围和护栏设置。Content-Length 等传输字段自动重算，Host 需与 URL 一致。</p>
   {error&&<IntegrationError>{error}</IntegrationError>}
   {result&&<section className="traffic-replay-result" aria-label="重放结果"><div><strong>已保存重放记录</strong><span>{result.method} · {result.status||result.state}</span></div><code>{result.id}</code>{result.error&&<p className="field-error">{result.error}</p>}<details><summary>查看新的请求与响应</summary><h3>REQUEST</h3><pre>{packetView(result,'request')}</pre><h3>RESPONSE</h3><pre>{packetView(result,'response')}</pre></details><a className="inline-link" href={`?project=${encodeURIComponent(result.project_id)}&task=${encodeURIComponent(result.task_id)}&flow=${encodeURIComponent(result.id)}#traffic`}>在流量审计中查看</a></section>}
  </div><div className="modal-footer"><ActionButton disabled={busy} onClick={onClose}>关闭</ActionButton><ActionButton className="primary" icon="send" disabled={busy||!url.trim()||!!result} onClick={()=>void send()}>{busy?'发送中…':result?'本次已发送':'发送重放'}</ActionButton></div>
 </FormDialog></div>
}
