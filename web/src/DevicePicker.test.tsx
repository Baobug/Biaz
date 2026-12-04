import {act,fireEvent,render,screen,waitFor} from '@testing-library/react'
import {expect,it,vi} from 'vitest'
import DevicePicker from './DevicePicker'

const device={serial:'emulator-5554',registered:true,state:'online',name:'测试模拟器',model:'Pixel',platform:'android',emulator:true,root_status:'shell',android_version:'15'}
const response=(devices=[device])=>({ok:true,json:async()=>({devices})}) as Response

it('refreshes the device list without submitting the surrounding task form',async()=>{
 const fetcher=vi.fn(async(_path:string)=>response());vi.stubGlobal('fetch',fetcher)
 const submitted=vi.fn((event:React.FormEvent)=>event.preventDefault())
 render(<form onSubmit={submitted}><DevicePicker value={device.serial} onChange={vi.fn()}/></form>)
 await screen.findByRole('option',{name:/测试模拟器/})
 expect(screen.getByRole('button',{name:'刷新可选设备'})).toHaveAttribute('type','button')
 fireEvent.click(screen.getByRole('button',{name:'刷新可选设备'}))
 expect(submitted).not.toHaveBeenCalled()
 await waitFor(()=>expect(fetcher).toHaveBeenCalledTimes(2))
 expect(fetcher.mock.calls.every(([path])=>path==='/api/devices')).toBe(true)
})

it('keeps the selector enabled and its value stable during background refresh',async()=>{
 let release!:(value:Response)=>void
 const refresh=new Promise<Response>(resolve=>{release=resolve})
 const fetcher=vi.fn().mockResolvedValueOnce(response()).mockReturnValueOnce(refresh);vi.stubGlobal('fetch',fetcher)
 const changed=vi.fn()
 render(<DevicePicker value={device.serial} onChange={changed}/>)
 const select=screen.getByRole('combobox',{name:'执行设备 / 模拟器'})
 await screen.findByRole('option',{name:/测试模拟器/})
 fireEvent.click(screen.getByRole('button',{name:'刷新可选设备'}))
 expect(select).toBeEnabled();expect(select).toHaveValue(device.serial)
 expect(screen.getByRole('option',{name:'请选择已注册设备或模拟器'})).toBeInTheDocument()
 expect(screen.getByRole('button',{name:'刷新可选设备'})).toBeDisabled()
 await act(async()=>release(response([{...device,name:'更新后的模拟器'}])))
 expect(await screen.findByRole('option',{name:/更新后的模拟器/})).toBeInTheDocument()
 expect(select).toHaveValue(device.serial);expect(changed).not.toHaveBeenCalled()
})

it('keeps the last device list when refresh fails and permits retry',async()=>{
 const fetcher=vi.fn().mockResolvedValueOnce(response()).mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(response());vi.stubGlobal('fetch',fetcher)
 render(<DevicePicker value={device.serial} onChange={vi.fn()}/>)
 await screen.findByRole('option',{name:/测试模拟器/})
 fireEvent.click(screen.getByRole('button',{name:'刷新可选设备'}))
 expect(await screen.findByRole('alert')).toHaveTextContent('无法连接 Baiz 后端')
 expect(screen.getByRole('combobox')).toHaveValue(device.serial)
 expect(screen.getByRole('option',{name:/测试模拟器/})).toBeInTheDocument()
 fireEvent.click(screen.getByRole('button',{name:'刷新可选设备'}))
 await waitFor(()=>expect(screen.queryByRole('alert')).not.toBeInTheDocument())
 expect(fetcher).toHaveBeenCalledTimes(3)
})

it('offers an explicit confirmation action without a refresh button',async()=>{
 vi.stubGlobal('fetch',vi.fn(async()=>response()))
 const confirmed=vi.fn(),changed=vi.fn()
 render(<DevicePicker value={device.serial} onChange={changed} confirm={{onClick:confirmed}}/>)
 await screen.findByRole('option',{name:/测试模拟器/})
 expect(screen.queryByRole('button',{name:'刷新可选设备'})).not.toBeInTheDocument()
 fireEvent.click(screen.getByRole('button',{name:'确定'}))
 expect(confirmed).toHaveBeenCalledTimes(1)
 expect(changed).not.toHaveBeenCalled()
})
