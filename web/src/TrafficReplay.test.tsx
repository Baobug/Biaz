import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import TrafficReplay from './TrafficReplay'
import ReportTraffic from './ReportTraffic'
import type { TrafficDetail } from './TrafficPage'
import { encodeBody, packetView, requestBodyDraft } from './TrafficPacket'
import type { Task } from './types'
const message={protocol:'HTTP/1.1',headers:{},body_base64:'',bytes:0,truncated:false,read_complete:true,sha256:'synthetic',text:'',text_available:true}
const detail:TrafficDetail={id:'original',project_id:'p',task_id:'t',queue_id:'q',run_id:'run',module:'backend',method:'POST',url:'https://api.baiz.test/items',host:'api.baiz.test',path:'/items',scheme:'https',status:200,state:'completed',payload_kind:'http_plaintext',started_at:'2026-10-23T00:00:00Z',content_type:'application/json',duration_ms:20,request_bytes:2,response_bytes:2,request_truncated:false,response_truncated:false,request:{...message,headers:{Host:['api.baiz.test'],Cookie:['account=A']},body_base64:encodeBody('{}')},response:{...message,headers:{'Set-Cookie':['one=1','two=2']},body_base64:encodeBody('{"ok":true}')},representation:'HTTP 明文'}
describe('auditable traffic replay',()=>{
 it('only sends after an explicit click and preserves the edited request and new trace',async()=>{
  const fetcher=vi.fn(async(_path:string,_init?:RequestInit)=>({ok:true,json:async()=>({...detail,id:'new-flow',replay_of:'original',source:'replay'})}));vi.stubGlobal('fetch',fetcher)
  const changed=vi.fn();render(<TrafficReplay detail={detail} onClose={vi.fn()} onReplayed={changed}/>);
  expect(fetcher).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('重放正文'),{target:{value:'{"owner":"自有对象"}'}})
  fireEvent.click(screen.getByRole('button',{name:'发送重放'}))
  await screen.findByText('已保存重放记录')
  expect(fetcher).toHaveBeenCalledOnce();const body=JSON.parse(fetcher.mock.calls[0][1]!.body as string)
  expect(body).toMatchObject({project_id:'p',task_id:'t',method:'POST',headers:{Cookie:['account=A']},body_base64:encodeBody('{"owner":"自有对象"}')})
  expect(changed).toHaveBeenCalledWith(expect.objectContaining({id:'new-flow',replay_of:'original'}))
  expect(screen.getByRole('button',{name:'本次已发送'})).toBeDisabled()
  fireEvent.change(screen.getByLabelText('重放正文'),{target:{value:'{}'}})
  expect(screen.getByRole('button',{name:'发送重放'})).toBeEnabled()
 })
 it('shows a blocked replay without claiming a successful send',async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>({ok:false,json:async()=>({error:'护栏拦截重放'})})))
  render(<TrafficReplay detail={detail} onClose={vi.fn()}/>);fireEvent.click(screen.getByRole('button',{name:'发送重放'}))
  expect(await screen.findByRole('alert')).toHaveTextContent('护栏拦截重放');expect(screen.queryByText('已保存重放记录')).not.toBeInTheDocument()
 })
 it('keeps compressed and binary capture bytes lossless',()=>{
  const binary={...detail,request:{...detail.request,body_base64:'AP8B',headers:{'Content-Encoding':['gzip']}}}
  expect(requestBodyDraft(binary)).toEqual({format:'base64',value:'AP8B'})
  expect(packetView(binary,'request')).toContain('AP8B')
  expect(packetView(detail,'response')).toContain('Set-Cookie: one=1\r\nSet-Cookie: two=2')
 })
 it('loads report packet originals on demand and opens the same replay editor',async()=>{
  const fetcher=vi.fn(async()=>({ok:true,json:async()=>detail}));vi.stubGlobal('fetch',fetcher)
  const task={id:'t',project_id:'p',report_traffic:[{id:'original',note:'自有对象对照'}]} as Task
  render(<ReportTraffic task={task}/>);expect(fetcher).not.toHaveBeenCalled()
  fireEvent.click(screen.getByText('自有对象对照'))
  await screen.findByText(/Cookie: account=A/)
  fireEvent.click(screen.getByRole('button',{name:'重放请求'}))
  expect(screen.getByRole('dialog')).toBeInTheDocument();expect(screen.getByLabelText('重放 URL')).toHaveValue(detail.url)
 })
})
