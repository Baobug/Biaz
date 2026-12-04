import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import IntelligencePage from './IntelligencePage'
import type {Intelligence,Project} from './types'
const p:Project={id:'p',name:'合成项目',scope:['https://api.example.test'],description:'',created_at:'2026-10-20T00:00:00Z'}
const base={project_id:p.id,task_id:'t',masked:false,source:'synthetic',scope_status:'in_scope',created_at:p.created_at}
const rows:Intelligence[]=[{...base,id:'nginx',type:'web_service',name:'边缘网关',value:'nginx',version:'1.24.0',asset:'https://api.example.test',notes:'反向代理'},{...base,id:'db',type:'database',name:'订单数据库',value:'PostgreSQL',version:'15.4',asset:'db.example.test:5432'},{...base,id:'api',type:'endpoint',name:'用户查询',value:'https://api.example.test/v1/users',method:'GET'},{...base,id:'token',type:'token',value:'synthetic-raw-token',encrypted:true}]
const response=(body:unknown,status=200)=>({ok:status<400,status,json:async()=>body}) as Response
const tasks=[{id:'t',project_id:p.id,name:'合成审计',module:'backend' as const,status:'running'}]
describe('technical intelligence catalog',()=>{
 it('searches versions and assets and shows credentials in full',async()=>{
  const writeText=vi.fn(async()=>{});Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText}})
  render(<IntelligencePage items={rows} project={p} tasks={tasks} onChanged={vi.fn(async()=>{})}/>);
  expect(screen.getByText('synthetic-raw-token')).toBeInTheDocument();expect(screen.queryByText(/••••/)).not.toBeInTheDocument();fireEvent.click(screen.getByRole('button',{name:'复制 Token'}));await waitFor(()=>expect(writeText).toHaveBeenCalledWith('synthetic-raw-token'))
  fireEvent.change(screen.getByLabelText('搜索情报'),{target:{value:'15.4'}});expect(screen.getByText('订单数据库')).toBeInTheDocument();expect(screen.queryByText('边缘网关')).not.toBeInTheDocument();fireEvent.change(screen.getByLabelText('搜索情报'),{target:{value:'api.example.test'}});expect(screen.getByText('边缘网关')).toBeInTheDocument();expect(screen.getByText('用户查询')).toBeInTheDocument()
 })
 it('creates a versioned service record bound to the selected task',async()=>{
  const fetcher=vi.fn(async()=>response(rows[0],201));vi.stubGlobal('fetch',fetcher);const changed=vi.fn(async()=>{})
  render(<IntelligencePage items={[]} project={p} taskId="t" tasks={tasks} onChanged={changed}/>);fireEvent.click(screen.getByRole('button',{name:'添加情报'}));const form=within(screen.getByRole('dialog'))
  fireEvent.change(form.getByLabelText('情报类型'),{target:{value:'web_service'}});fireEvent.change(form.getByLabelText('名称（可选）'),{target:{value:'边缘网关'}});fireEvent.change(form.getByLabelText('版本（可选）'),{target:{value:'1.24.0'}});fireEvent.change(form.getByLabelText('情报内容'),{target:{value:'nginx'}});fireEvent.change(form.getByLabelText('关联资产（可选）'),{target:{value:'https://api.example.test'}});fireEvent.change(form.getByLabelText('来源说明'),{target:{value:'响应头 Server'}});fireEvent.click(form.getByRole('button',{name:'保存情报'}))
  await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/intelligence',expect.objectContaining({method:'POST',body:JSON.stringify({project_id:'p',task_id:'t',type:'web_service',name:'边缘网关',value:'nginx',version:'1.24.0',asset:'https://api.example.test',method:'',source:'响应头 Server',notes:''})})));expect(changed).toHaveBeenCalled()
 })
 it('edits original records and deletes only after choosing delete',async()=>{
  const fetcher=vi.fn(async(_path:string,_init?:RequestInit)=>response(rows[0]));vi.stubGlobal('fetch',fetcher)
  render(<IntelligencePage items={[rows[0]]} project={p} tasks={tasks} onChanged={vi.fn(async()=>{})}/>);fireEvent.click(screen.getByRole('button',{name:'编辑'}));const form=within(screen.getByRole('dialog'));expect(form.getByLabelText('情报内容')).toHaveValue('nginx');fireEvent.change(form.getByLabelText('版本（可选）'),{target:{value:'1.26.0'}});fireEvent.click(form.getByRole('button',{name:'保存情报'}));await waitFor(()=>expect(screen.queryByRole('dialog')).not.toBeInTheDocument());expect(fetcher.mock.calls[0][0]).toBe('/api/intelligence/nginx')
  fireEvent.click(screen.getByRole('button',{name:'删除'}));expect(fetcher).toHaveBeenCalledTimes(1);fireEvent.click(screen.getByRole('button',{name:'删除记录'}));await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/intelligence/nginx?project_id=p&task_id=t',expect.objectContaining({method:'DELETE'})))
 })
 it('saves discovery provenance, purpose, value rationale, and validation conditions',async()=>{
  const fetcher=vi.fn(async(_path:string,_init?:RequestInit)=>response(rows[0],201));vi.stubGlobal('fetch',fetcher)
  render(<IntelligencePage items={[]} project={p} taskId="t" tasks={tasks} onChanged={vi.fn(async()=>{})}/>)
  fireEvent.click(screen.getByRole('button',{name:'添加情报'}));const form=within(screen.getByRole('dialog'))
  fireEvent.change(form.getByLabelText('情报内容'),{target:{value:'合法网络组件的观察'}})
  fireEvent.click(form.getByText('发现位置、作用与利用价值',{exact:true}))
  fireEvent.change(form.getByLabelText('发现位置'),{target:{value:'sources/Profile.java:42'}})
  fireEvent.change(form.getByLabelText('发现方式 / 工具'),{target:{value:'jadx CLI + rg'}})
  fireEvent.change(form.getByLabelText('原始证据'),{target:{value:'synthetic observed snippet'}})
  fireEvent.change(form.getByLabelText('具体作用'),{target:{value:'统一发送当前测试账号请求'}})
  fireEvent.change(form.getByLabelText('利用价值（研究判断）'),{target:{value:'medium'}})
  fireEvent.change(form.getByLabelText('利用价值依据'),{target:{value:'可以定位请求构造与身份基线'}})
  fireEvent.change(form.getByLabelText('使用前提'),{target:{value:'自有账号与明确会话'}})
  fireEvent.change(form.getByLabelText('下一步验证'),{target:{value:'只读核对当前账号与对象归属'}})
  fireEvent.click(form.getByRole('button',{name:'保存情报'}))
  await waitFor(()=>expect(fetcher).toHaveBeenCalled())
  expect(JSON.parse(String(fetcher.mock.calls[0][1]?.body)).details).toMatchObject({discovery_location:'sources/Profile.java:42',discovery_method:'jadx CLI + rg',evidence:'synthetic observed snippet',purpose:'统一发送当前测试账号请求',value_level:'medium',value_reason:'可以定位请求构造与身份基线',prerequisites:'自有账号与明确会话',next_validation:'只读核对当前账号与对象归属'})
 })
 it('shows and searches value assessments separately from vulnerability severity',()=>{
  const detailed={...rows[0],details:{discovery_location:'sources/Network.java:81',purpose:'统一网络请求',value_level:'high' as const,value_reason:'已知请求基线可复用',limitations:'未证明业务边界突破'}}
  render(<IntelligencePage items={[detailed]} project={p} tasks={tasks} onChanged={vi.fn(async()=>{})}/>)
  expect(screen.getByText('重要性 高')).toBeInTheDocument();expect(screen.getByText('统一网络请求')).toBeInTheDocument()
  fireEvent.change(screen.getByLabelText('搜索情报'),{target:{value:'Network.java:81'}})
  expect(screen.getByText('边缘网关')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button',{name:'查看详情'}))
  fireEvent.click(screen.getByText('发现证据与利用价值分析',{exact:true}))
  expect(screen.getByText('未证明业务边界突破')).toBeInTheDocument()
 })

})
