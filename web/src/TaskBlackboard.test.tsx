import {act,fireEvent,render,screen,within} from '@testing-library/react'
import {describe,it,expect,vi} from 'vitest'
import TaskBlackboard from './TaskBlackboard'

const entries=[{id:'one',key:'hypothesis/fixture',kind:'hypothesis',title:'受控入口待补证',body:'原始观察 full raw',status:'needs_evidence',version:3,run_id:'run',owner:'worker',lease_until:'2026-10-26T08:00:00Z',evidence_ids:['proof'],hypothesis:{entry:{description:'真实入口'},gate:{description:'会话条件'},bridge:{description:'桥能力'},sink:{description:'待证影响'}}},{id:'two',key:'observation/done',kind:'observation',title:'已排除观察',body:'已观察到正常拒绝',status:'resolved',version:1,run_id:'run',evidence_ids:[]}]
describe('blackboard cards',()=>{
 it('keeps internal IDs out of card headings and retains the original label in details',async()=>{
  const original='组合假设 · intel_d5950fe0afd779e6f402f155'
  vi.stubGlobal('fetch',vi.fn().mockResolvedValue({ok:true,json:async()=>({entries:[{...entries[0],title:original}]})}))
  render(<TaskBlackboard taskId="task" running={false}/>)
  const card=await screen.findByRole('article',{name:'验证方案'})
  expect(within(card).getByRole('heading',{name:'验证方案'})).toBeInTheDocument();expect(screen.queryByText(original)).not.toBeInTheDocument()
  fireEvent.click(within(card).getByText('查看完整条目'));expect(await screen.findByText(`原始标题：${original}`)).toBeInTheDocument()
 })
 it('shows concise cards with state filtering, search and complete evidence on demand',async()=>{
  vi.stubGlobal('fetch',vi.fn().mockResolvedValue({ok:true,json:async()=>({entries})}))
  render(<TaskBlackboard taskId="task" running={false}/>)
  const card=await screen.findByRole('article',{name:'受控入口待补证'})
  expect(screen.getAllByRole('article')).toHaveLength(2)
  expect(within(card).getByText('验证方案')).toBeInTheDocument()
  expect(screen.queryByText('真实入口')).not.toBeInTheDocument()
  fireEvent.click(within(card).getByText('查看完整条目'))
  expect(await screen.findByText('真实入口')).toBeInTheDocument();expect(screen.getByText(/租期至 2026\/10\/26 16:00/)).toBeInTheDocument()
  fireEvent.click(within(screen.getByRole('group',{name:'黑板状态筛选'})).getByRole('button',{name:/待补证/}))
  expect(screen.getAllByRole('article')).toHaveLength(1)
  fireEvent.change(screen.getByLabelText('搜索黑板'),{target:{value:'不存在的线索'}})
  expect(screen.getByText('没有匹配的共享条目。')).toBeInTheDocument()
 })
 it('clears old task cards and releases its refresh timer',async()=>{
  vi.useFakeTimers()
  vi.stubGlobal('fetch',vi.fn(async(input:string)=>({ok:true,json:async()=>({entries:input.includes('/first/')?entries:[]})})))
  const view=render(<TaskBlackboard taskId="first" running/>)
  await act(async()=>{})
  expect(screen.getAllByRole('article')).toHaveLength(2)
  view.rerender(<TaskBlackboard taskId="second" running/>)
  await act(async()=>{})
  expect(screen.queryByRole('article')).not.toBeInTheDocument()
  view.unmount();expect(vi.getTimerCount()).toBe(0)
 })
 it('keeps cached cards visible when a refresh response is unavailable',async()=>{
  vi.useFakeTimers()
  const fetcher=vi.fn().mockResolvedValueOnce({ok:true,json:async()=>({entries})}).mockResolvedValue({ok:true,json:async()=>({entries:null})})
  vi.stubGlobal('fetch',fetcher)
  const view=render(<TaskBlackboard taskId="task" running/>);await act(async()=>{})
  await act(async()=>{await vi.advanceTimersByTimeAsync(5000)})
  expect(screen.getByRole('status')).toHaveTextContent('黑板暂时无法读取，保留上次结果。')
  expect(screen.getAllByRole('article')).toHaveLength(2)
  view.unmount();expect(vi.getTimerCount()).toBe(0)
 })
})
