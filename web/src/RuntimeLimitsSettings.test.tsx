import {fireEvent,render,screen,waitFor} from '@testing-library/react'
import {expect,it,vi} from 'vitest'
import RuntimeLimitsSettings from './RuntimeLimitsSettings'

const json=(body:unknown,ok=true)=>({ok,status:ok?200:400,json:async()=>body}) as Response
it('loads saved limits and saves the agent and shared tool limits independently',async()=>{
 const fetcher=vi.fn(async(_path:string,init?:RequestInit)=>json(init?.method?JSON.parse(String(init.body)):{agent_concurrency:3,tool_concurrency:1}));vi.stubGlobal('fetch',fetcher)
 render(<RuntimeLimitsSettings/>);fireEvent.click(screen.getByText('并发与资源调度'));
 await waitFor(()=>expect(screen.getByRole('spinbutton',{name:/Agent 并发上限/})).toBeEnabled())
 expect(screen.getByRole('spinbutton',{name:/Agent 并发上限/})).toHaveValue(3)
 fireEvent.change(screen.getByRole('spinbutton',{name:/逆向工具并发上限/}),{target:{value:'2'}})
 fireEvent.click(screen.getByRole('button',{name:'保存并发配置'}))
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/runtime/limits',expect.objectContaining({method:'PUT',body:'{"agent_concurrency":3,"tool_concurrency":2,"light_tool_concurrency":3,"tool_memory_mib":6144}'})))
 expect(await screen.findByRole('status')).toHaveTextContent('并发配置已保存')
})
it('keeps the form disabled after load failure and preserves the draft after save failure',async()=>{
 let readable=false
 const fetcher=vi.fn(async(_path:string,init?:RequestInit)=>init?.method?json({error:'保存失败'},false):json(readable?{agent_concurrency:2,tool_concurrency:1}:{}));vi.stubGlobal('fetch',fetcher)
 render(<RuntimeLimitsSettings/>);fireEvent.click(screen.getByText('并发与资源调度'));await screen.findByText('未能读取并发配置，请重新读取后保存。')
 expect(screen.getByRole('button',{name:'保存并发配置'})).toBeDisabled()
 readable=true;fireEvent.click(screen.getByRole('button',{name:'重新读取并发配置'}));await waitFor(()=>expect(screen.getByRole('button',{name:'保存并发配置'})).toBeEnabled())
 fireEvent.change(screen.getByRole('spinbutton',{name:/Agent 并发上限/}),{target:{value:'6'}});fireEvent.click(screen.getByRole('button',{name:'保存并发配置'}))
 expect(await screen.findByRole('alert')).toHaveTextContent('保存失败')
 expect(screen.getByRole('spinbutton',{name:/Agent 并发上限/})).toHaveValue(6)
})
