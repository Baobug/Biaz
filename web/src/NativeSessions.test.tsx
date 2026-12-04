import {fireEvent,render,screen,waitFor} from '@testing-library/react'
import {describe,it,expect,vi} from 'vitest'
import NativeSessions from './NativeSessions'
class FakeEventSource{static last:FakeEventSource;listener?:(e:MessageEvent)=>void;close=vi.fn();constructor(public url:string){FakeEventSource.last=this}addEventListener(_name:string,fn:(e:MessageEvent)=>void){this.listener=fn}}
describe('native runtime sessions',()=>{
 it('streams events and submits steering with a stable request identifier',async()=>{
  vi.stubGlobal('EventSource',FakeEventSource)
  const fetcher=vi.fn(async(_path:string,init?:RequestInit)=>({ok:true,status:200,json:async()=>init?.method?{accepted:true}:[{id:'s',turn_id:'t',phase:'streaming',usage:{total_tokens:42}}]} as Response));vi.stubGlobal('fetch',fetcher)
  const {unmount}=render(<NativeSessions taskId="task"/>);fireEvent.click(await screen.findByRole('button',{name:/主 Agent/}));expect(FakeEventSource.last.url).toContain('/s/events?stream=1');fireEvent.click(screen.getByText('补充执行信息'));fireEvent.change(screen.getByLabelText('补充执行信息'),{target:{value:'核对现有证据'}});fireEvent.click(screen.getByText('发送补充信息'))
  await waitFor(()=>expect(fetcher.mock.calls.some(([p])=>p.endsWith('/steer'))).toBe(true));const sent=fetcher.mock.calls.find(([p])=>p.endsWith('/steer'))!;expect(JSON.parse(String(sent[1]?.body))).toMatchObject({message:'核对现有证据',command_id:expect.any(String)});unmount();expect(FakeEventSource.last.close).toHaveBeenCalled()
 })
 it('keeps the surrounding workbench usable when the session API returns invalid records',async()=>{vi.stubGlobal('fetch',vi.fn(async()=>({ok:true,status:200,json:async()=>[{id:'old-run',status:'running'}]} as Response)));render(<NativeSessions taskId="task"/>);await waitFor(()=>expect(fetch).toHaveBeenCalled());expect(screen.queryByText('Agent 会话与实时进度')).not.toBeInTheDocument()})
})
