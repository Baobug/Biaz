import {act,fireEvent,render,screen,waitFor,within} from '@testing-library/react'
import {afterEach,expect,it,vi} from 'vitest'
import NativeSessions from './NativeSessions'
import RuntimeRuns from './RuntimeRuns'
import {progressItems,type RuntimeEvent} from './executionHistory'

class Stream{
 static last:Stream
 listener?:(event:MessageEvent)=>void
 close=vi.fn()
 constructor(public url:string){Stream.last=this}
 addEventListener(_name:string,listener:(event:MessageEvent)=>void){this.listener=listener}
 send(event:RuntimeEvent){this.listener?.({data:JSON.stringify(event)} as MessageEvent)}
}
const response=(value:unknown)=>({ok:true,status:200,json:async()=>value})
const sessions=[
 {id:'session_old',phase:'completed',updated_at:'2026-10-27T00:00:00Z',usage:{total_tokens:20}},
 {id:'session_live',parent_id:'session_old',phase:'streaming',updated_at:'2026-10-27T02:00:00Z',usage:{total_tokens:40}},
 {id:'session_issue',role_id:'intel-recorder',phase:'failed',error:'记录暂不可用',updated_at:'2026-10-27T01:00:00Z',usage:{total_tokens:30}},
]
afterEach(()=>vi.unstubAllGlobals())

it('keeps recent sessions first and combines status and role filters',async()=>{
 vi.stubGlobal('EventSource',Stream);vi.stubGlobal('fetch',vi.fn(async()=>response(sessions)))
 render(<NativeSessions taskId="task-one"/>);const list=await screen.findByLabelText('会话列表')
 expect(within(list).getAllByRole('button')[0]).toHaveAccessibleName(/session_live/)
 const filters=screen.getByRole('group',{name:'会话状态筛选'});fireEvent.click(within(filters).getByRole('button',{name:/进行中/}))
 expect(within(list).getAllByRole('button')).toHaveLength(1);expect(within(list).getByRole('button')).toHaveAccessibleName(/session_live/)
 fireEvent.click(within(filters).getByRole('button',{name:/需关注/}));fireEvent.change(screen.getByLabelText('会话角色筛选'),{target:{value:'情报记录员'}})
 expect(within(list).getAllByRole('button')).toHaveLength(1);expect(within(list).getByRole('button')).toHaveAccessibleName(/session_issue/)
})

it('shows concise live progress while keeping the full raw record on demand',async()=>{
 vi.stubGlobal('EventSource',Stream);vi.stubGlobal('fetch',vi.fn(async()=>response([sessions[1]])))
 const view=render(<NativeSessions taskId="task-one"/>);fireEvent.click(await screen.findByRole('button',{name:/session_live/}))
 act(()=>{
  Stream.last.send({id:1,kind:'turn.phase',at:'2026-10-27T02:00:00Z',data:{to:'streaming'}})
  Stream.last.send({id:2,kind:'model.started',at:'2026-10-27T02:00:01Z',data:{request_id:'request-one',model:'synthetic'}})
  Stream.last.send({id:3,kind:'message.delta',at:'2026-10-27T02:00:02Z',data:{request_id:'request-one',message_id:'message-one',text:'正在核对'}})
  Stream.last.send({id:4,kind:'message.delta',at:'2026-10-27T02:00:03Z',data:{request_id:'request-one',message_id:'message-one',text:'实际证据'}})
  Stream.last.send({id:5,kind:'future.event',at:'2026-10-27T02:00:04Z',data:{raw:'RAW-LOCAL-ORIGINAL'}})
 })
 expect(screen.getByLabelText('关键执行进度')).toHaveTextContent('正在核对实际证据')
 expect(screen.queryByText(/RAW-LOCAL-ORIGINAL/)).not.toBeInTheDocument()
 fireEvent.click(screen.getByText('原始事件'));expect(screen.getByText(/RAW-LOCAL-ORIGINAL/)).toBeInTheDocument()
 const stream=Stream.last;view.rerender(<NativeSessions taskId="task-two"/>);expect(stream.close).toHaveBeenCalled()
 expect(screen.queryByLabelText('选中会话详情')).not.toBeInTheDocument()
})

it('merges completed operations in the progress projection without changing source records',()=>{
 const events:RuntimeEvent[]=[{id:1,kind:'tool.started',at:'',data:{id:'tool-one',name:'read'}},{id:2,kind:'tool.completed',at:'',data:{call:{id:'tool-one',name:'read'},result:{Text:'真实原文'}}},{id:3,kind:'turn.phase',at:'',data:{to:'building_context'}}]
 const original=JSON.stringify(events),items=progressItems(events)
 expect(items).toHaveLength(1);expect(items[0].title).toBe('read执行完成');expect(items[0].description).toBe('真实原文');expect(JSON.stringify(events)).toBe(original)
})

it('preserves the explicit reconciliation action and avoids presenting steering for finished sessions',async()=>{
 const fetcher=vi.fn(async(_path:string,init?:RequestInit)=>response(init?.method?{accepted:true}:[{...sessions[0],dispatching:'call_unknown'}]))
 vi.stubGlobal('EventSource',Stream);vi.stubGlobal('fetch',fetcher);render(<NativeSessions taskId="task-one"/>);fireEvent.click(await screen.findByRole('button',{name:/session_old/}))
 expect(screen.queryByText('补充执行信息')).not.toBeInTheDocument();expect(screen.getByText('工具结果待核对')).toBeInTheDocument()
 fireEvent.change(screen.getByLabelText('核对后的执行观察'),{target:{value:'已检查实际产物'}});fireEvent.click(screen.getByRole('button',{name:'保存核对结果'}))
 await waitFor(()=>expect(fetcher.mock.calls.some(([url])=>url.endsWith('/reconcile'))).toBe(true))
 const call=fetcher.mock.calls.find(([url])=>url.endsWith('/reconcile'))!;expect(JSON.parse(String(call[1]?.body))).toEqual({call_id:'call_unknown',observation:'已检查实际产物'})
})

it('keeps module output collapsed, sorts attempts and retains complete results when expanded',async()=>{
 const output=JSON.stringify({summary:'已完成真实证据核对',details:'x'.repeat(1600)+'RAW-OUTPUT-TAIL'})
 const runs=[{id:'old-run',module:'backend',agent_name:'服务端总览',status:'completed',created_at:'2026-10-27T00:00:00Z',output:'旧结果'},{id:'new-run',module:'reverse',agent_name:'客户端总览',status:'failed',created_at:'2026-10-27T02:00:00Z',output,error:'合成模型错误'}]
 const fetcher=vi.fn(async(url:string,_init?:RequestInit)=>response(url.startsWith('/api/runtime/runs')?runs:[]));vi.stubGlobal('fetch',fetcher)
 render(<RuntimeRuns projectId="project-one" taskId="task-one"/>);await screen.findByText('客户端模块 · 客户端总览')
 const rows=screen.getByLabelText('模块执行记录').querySelectorAll('.history-run')
 expect(rows[0]).toHaveTextContent('客户端模块');expect(rows[0]).not.toHaveAttribute('open');expect(screen.queryByText(/RAW-OUTPUT-TAIL/)).not.toBeInTheDocument()
 fireEvent.click(screen.getByText('客户端模块 · 客户端总览'));expect(screen.getByText('已完成真实证据核对')).toBeInTheDocument();expect(screen.getByText('合成模型错误')).toBeInTheDocument();expect(screen.queryByText(/RAW-OUTPUT-TAIL/)).not.toBeInTheDocument()
 fireEvent.click(screen.getByText('完整执行输出'));expect(screen.getByText(/RAW-OUTPUT-TAIL/)).toBeInTheDocument()
 const filters=screen.getByRole('group',{name:'模块状态筛选'});fireEvent.click(within(filters).getByRole('button',{name:/需关注/}));expect(screen.queryByText('服务端模块 · 服务端总览')).not.toBeInTheDocument()
 expect(fetcher.mock.calls.every(([,init])=>!init?.method)).toBe(true)
})

it('shows initial budget sources and keeps legacy budget errors readable without inventing limits',async()=>{
 const base={module:'reverse',status:'interrupted',created_at:'2026-10-27T01:00:00Z'}
 const runs=[
  {...base,id:'with-budget',agent_name:'有快照',model:'synthetic-model',initial_budget:{context_window:128000,default_context_window:true,output_reserve:4096,default_output_reserve:false}},
  {...base,id:'legacy',agent_name:'历史记录',error:'recent context exceeds input budget'},
 ]
 vi.stubGlobal('fetch',vi.fn(async(url:string)=>response(url.startsWith('/api/runtime/runs')?runs:[])))
 render(<RuntimeRuns projectId="project-one" taskId="task-one"/>)
 fireEvent.click(await screen.findByText('客户端模块 · 有快照'))
 fireEvent.click(screen.getByText('执行信息'))
 expect(screen.getByText('synthetic-model')).toBeInTheDocument()
 expect(screen.getByText('128,000 tokens · 宿主默认')).toBeInTheDocument()
 expect(screen.getByText('4,096 tokens · 任务配置')).toBeInTheDocument()
 fireEvent.click(screen.getByText('客户端模块 · 历史记录'))
 expect(screen.getByText(/历史记录未保存预算分项/)).toBeInTheDocument()
 fireEvent.click(screen.getByText('原始错误记录'))
 expect(screen.getByText('recent context exceeds input budget')).toBeInTheDocument()
})
