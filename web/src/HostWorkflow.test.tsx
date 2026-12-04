import {fireEvent,render,screen,waitFor} from '@testing-library/react'
import {expect,it,vi} from 'vitest'
import TaskBlackboard from './TaskBlackboard'
import ValidationWaitingUser from './ValidationWaitingUser'
import DeviceEnvironmentSettings from './DeviceEnvironmentSettings'
import type {Task} from './types'
const json=(value:unknown)=>({ok:true,json:async()=>value}) as Response
it('shows shared versions and the four-part hypothesis',async()=>{vi.stubGlobal('fetch',vi.fn(async()=>json({entries:[{id:'b1',key:'hypothesis/lead',title:'route gate',kind:'hypothesis',status:'open',version:3,run_id:'run',thread_id:'child',body:'bounded shared fact',evidence_ids:['command1'],hypothesis:{entry:{description:'entry fact'},gate:{description:'gate fact'},bridge:{description:'bridge fact'},sink:{description:'sink fact'},requires_login:false}}]})));render(<TaskBlackboard taskId="t" running={false}/>);await screen.findByText(/route gate/);expect(screen.getByText(/版本 3/)).toBeInTheDocument();fireEvent.click(screen.getByText('查看完整条目'));expect(await screen.findByText(/bridge fact/)).toBeInTheDocument()})
it('only resumes waiting validation with an explicit user decision',async()=>{const mutate=vi.fn(async()=>({}));render(<ValidationWaitingUser task={{id:'t',status:'waiting_user',validation:{status:'waiting_user',candidates:[],agent_ready:true,login_gate:{state:'waiting_user',reason:'startup says logged out'}}} as unknown as Task} busy={false} onMutate={mutate}/>);expect(mutate).not.toHaveBeenCalled();fireEvent.click(screen.getByRole('button',{name:'本次不提供登录态'}));await waitFor(()=>expect(mutate).toHaveBeenCalledWith('/api/tasks/t/validation/login',{decision:'continue_without_login'},expect.any(String)))})
it('saves CA and capture policy at the device endpoint',async()=>{const fetcher=vi.fn(async(_path:string,init?:RequestInit)=>json({serial:'s1',config:init?.method==='PUT'?JSON.parse(String(init.body)):{enabled:true,https_mode:'auto',auto_root:true},status:'ready',certificate:'installed_system',capture:'installed',vpn:'authorized',ui:'installed',proxy:'managed_vpn_idle',root:'root'}));vi.stubGlobal('fetch',fetcher);render(<DeviceEnvironmentSettings serial="s1" emulator/>);const select=await screen.findByRole('combobox',{name:'HTTPS 抓包方式 s1'});fireEvent.change(select,{target:{value:'opaque'}});fireEvent.click(screen.getByRole('button',{name:'保存设备设置'}));await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/devices/s1/environment',expect.objectContaining({method:'PUT',body:'{"enabled":true,"https_mode":"opaque","auto_root":true}'})));expect(screen.getByRole('link',{name:'下载设备 CA'})).toHaveAttribute('href','/api/devices/s1/environment/ca')})

it('confirms the device CA fingerprint displayed to the user', async () => {
 const fingerprint = 'ab'.repeat(32)
 const fetcher = vi.fn(async () => json({
  serial:'s1',config:{enabled:true,https_mode:'auto',auto_root:true},status:'needs_attention',
  certificate:'manual_required',fingerprint,capture:'installed',vpn:'authorized',ui:'installed',
 }))
 vi.stubGlobal('fetch',fetcher)
 render(<DeviceEnvironmentSettings serial="s1" emulator/>)
 await screen.findByText(fingerprint)
 fireEvent.click(screen.getByRole('button',{name:'已在设备信任此 CA'}))
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/devices/s1/environment/manual-confirm',
  expect.objectContaining({method:'POST', body:JSON.stringify({fingerprint})})))
})
