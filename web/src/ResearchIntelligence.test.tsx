import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import IntelligencePage from './IntelligencePage'
import type { CapabilityAtom, Intelligence, Project } from './types'

const project:Project={id:'p',name:'研究项目',scope:[],description:'',created_at:'2026-10-20T00:00:00Z'}
const atom:CapabilityAtom={type:'profile.read_own',actor:'account-A',object:'profile-A',version:'2026.10',session:'session-A',state:'active',scope:'own-profile'}
const base={project_id:'p',task_id:'t',type:'note',value:'合法的单点能力',source:'合成观察记录',masked:false,scope_status:'unassessed',created_at:project.created_at}
const weak:Intelligence={...base,id:'weak',name:'自有档案读取',research:{kind:'weak_signal',truth:'true',source_severity:'info',facts:[{atom,truth:'true'}]}}
const rule:Intelligence={...base,id:'rule',name:'档案能力转换',research:{kind:'capability',truth:'unknown',conversion:{input:{actor:atom.actor,object:atom.object,version:atom.version,session:atom.session,state:atom.state},effect_scope:atom.scope,requires:{op:'and',terms:[{op:'atom',atom}]},add:[{...atom,type:'profile.prepare'}],consume:[{...atom,type:'nonce.once'}]}}}
const tasks=[{id:'t',project_id:'p',name:'当前任务',module:'backend' as const,status:'running'},{id:'other',project_id:'p',name:'其他任务',module:'backend' as const,status:'completed'}]
const response=(body:unknown)=>({ok:true,status:200,json:async()=>body}) as Response
describe('research intelligence',()=>{
 it('keeps weak signals and typed conversions searchable and outside delivery',()=>{
  render(<IntelligencePage items={[weak,rule]} project={project} taskId="t" tasks={tasks} onChanged={vi.fn(async()=>{})}/>)
  fireEvent.click(screen.getByRole('button',{name:'弱信号资产 1'}));expect(screen.getByText('自有档案读取')).toBeInTheDocument();expect(screen.queryByRole('heading',{name:'档案能力转换'})).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button',{name:'能力转换 1'}));expect(screen.getByRole('heading',{name:'档案能力转换'})).toBeInTheDocument();expect(screen.getByText('unknown · 待补证',{selector:'.intel-record .research-truth'})).toBeInTheDocument()
  fireEvent.change(screen.getByLabelText('搜索情报'),{target:{value:'session-A'}});expect(screen.getByRole('heading',{name:'档案能力转换'})).toBeInTheDocument()
  expect(screen.getByText('研究用途 · 不计入业务漏洞')).toBeInTheDocument()
 })
 it('saves low severity observations as structured research with unknown default',async()=>{
  const fetcher=vi.fn(async(_path:string,_init?:RequestInit)=>response(weak));vi.stubGlobal('fetch',fetcher)
  render(<IntelligencePage items={[]} project={project} taskId="t" tasks={tasks} onChanged={vi.fn(async()=>{})}/>)
  fireEvent.click(screen.getByRole('button',{name:'添加情报'}));const dialog=within(screen.getByRole('dialog'))
  fireEvent.change(dialog.getByLabelText('记录用途'),{target:{value:'weak_signal'}})
  expect(dialog.getByLabelText('事实 / 规则状态')).toHaveValue('unknown')
  fireEvent.change(dialog.getByLabelText('情报内容'),{target:{value:'合法能力的原始观察'}})
  fireEvent.change(dialog.getByLabelText('来源严重度（可选）'),{target:{value:'P4'}})
  fireEvent.change(dialog.getByLabelText('能力事实 JSON'),{target:{value:JSON.stringify([{atom,truth:'unknown'}])}})
  fireEvent.click(dialog.getByRole('button',{name:'保存情报'}))
  await waitFor(()=>expect(fetcher).toHaveBeenCalled())
  const payload=JSON.parse(String(fetcher.mock.calls[0][1]?.body));expect(payload.research).toMatchObject({kind:'weak_signal',truth:'unknown',source_severity:'P4',facts:[{atom,truth:'unknown'}]})
 })
 it('keeps intelligence records without exposing a standalone research workflow',()=>{
  const fetcher=vi.fn();vi.stubGlobal('fetch',fetcher)
  render(<IntelligencePage items={[weak,rule]} project={project} taskId="t" tasks={tasks} onChanged={vi.fn(async()=>{})}/>)
  expect(screen.getByRole('heading',{name:'自有档案读取'})).toBeInTheDocument()
  expect(screen.getByRole('heading',{name:'档案能力转换'})).toBeInTheDocument()
  expect(screen.queryByText('能力组合研究',{exact:true})).not.toBeInTheDocument()
  expect(screen.queryByLabelText('研究上下文')).not.toBeInTheDocument()
  expect(screen.queryByRole('button',{name:'推演所选转换'})).not.toBeInTheDocument()
  expect(fetcher).not.toHaveBeenCalled()
 })
 it('does not save invalid model JSON as stale structured data',async()=>{
  const fetcher=vi.fn(async(_path:string,_init?:RequestInit)=>response(rule));vi.stubGlobal('fetch',fetcher)
  render(<IntelligencePage items={[rule]} project={project} taskId="t" tasks={tasks} onChanged={vi.fn(async()=>{})}/>)
  fireEvent.click(screen.getByRole('button',{name:'编辑'}));const dialog=within(screen.getByRole('dialog'))
  fireEvent.change(dialog.getByLabelText('完整转换 JSON'),{target:{value:'{"requires": invalid'}});fireEvent.click(dialog.getByRole('button',{name:'保存情报'}))
  expect(await dialog.findByRole('alert')).toHaveTextContent('JSON 格式无效');expect(fetcher).not.toHaveBeenCalled()
 })
})
