import {fireEvent,render,screen,waitFor} from '@testing-library/react'
import {describe,expect,it,vi} from 'vitest'
import TaskCapturePicker from './TaskCapturePicker'
import ResourcePanel from './ResourcePanel'

const response=(value:unknown)=>({ok:true,status:200,json:async()=>value}) as Response
const catalog={serial:'emulator-5554',packages:['com.example.shop','com.other.reader'],apps:[{package:'com.example.shop',name:'示例购物'},{package:'com.other.reader',name:'Example Reader'}]}

describe('device app names',()=>{
 it('searches Chinese and English names and package IDs, submitting the package after keyboard selection',async()=>{
  const fetcher=vi.fn(async(path:string,init?:RequestInit)=>response(path.includes('/packages')?catalog:init?.method==='POST'?{id:'capture',serial:'emulator-5554',package:'com.example.shop',status:'completed',files:[],warnings:[]}:[]))
  vi.stubGlobal('fetch',fetcher)
  render(<TaskCapturePicker projectId="p" serial="emulator-5554"/>)
  fireEvent.click(screen.getByRole('button',{name:'列出第三方应用'}))
  await screen.findByRole('option',{name:'示例购物 com.example.shop'})
  const search=screen.getByRole('textbox',{name:'搜索应用名称或包名'})
  fireEvent.change(search,{target:{value:'READER'}})
  expect(screen.getByRole('option',{name:'Example Reader com.other.reader'})).toBeInTheDocument()
  expect(screen.queryByRole('option',{name:/示例购物/})).not.toBeInTheDocument()
  fireEvent.change(search,{target:{value:'com.example'}})
  expect(screen.getByRole('option',{name:/示例购物/})).toBeInTheDocument()
  fireEvent.change(search,{target:{value:'购物'}})
  fireEvent.keyDown(search,{key:'Enter'})
  expect(screen.getByRole('option',{name:/示例购物/})).toHaveAttribute('aria-selected','true')
  fireEvent.click(screen.getByRole('button',{name:'采集 APK 并入库'}))
  await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/resources',expect.objectContaining({method:'POST',body:JSON.stringify({project_id:'p',serial:'emulator-5554',package:'com.example.shop',apks:true,logs:false})})))
  expect(screen.queryByText(/64 MiB|128 MiB/)).not.toBeInTheDocument()
 })
 it('also searches application names in the device resource page',async()=>{
  const fetcher=vi.fn(async(path:string,init?:RequestInit)=>response(path.includes('/packages')?catalog:init?.method==='POST'?{id:'capture',serial:'emulator-5554',package:'com.example.shop',status:'completed',files:[],warnings:[]}:[]))
  vi.stubGlobal('fetch',fetcher)
  render(<ResourcePanel devices={[{serial:'emulator-5554',platform:'android',state:'online',registered:true,model:'Synthetic',android_version:'13',emulator:true,root_status:'root'}]}/>)
  fireEvent.change(screen.getByRole('combobox',{name:'已注册设备'}),{target:{value:'emulator-5554'}})
  fireEvent.click(screen.getByRole('button',{name:'列出第三方应用'}))
  await screen.findByRole('option',{name:/示例购物/})
  fireEvent.change(screen.getByRole('textbox',{name:'搜索应用名称或包名'}),{target:{value:'购物'}})
  fireEvent.click(screen.getByRole('option',{name:/示例购物/}))
  expect(screen.getByLabelText('Android 包名')).toHaveValue('com.example.shop')
  fireEvent.click(screen.getByRole('button',{name:'开始采集'}))
  await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/resources',expect.objectContaining({method:'POST',body:JSON.stringify({serial:'emulator-5554',package:'com.example.shop',apks:true,logs:false})})))
 })
 it('keeps the package fallback explicit while the companion is not ready',async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>response({serial:'emulator-5554',packages:['com.example.shop'],apps:[{package:'com.example.shop',name:'com.example.shop'}],warning:'应用名称暂不可用，请刷新'})))
  render(<TaskCapturePicker projectId="p" serial="emulator-5554"/>)
  fireEvent.click(screen.getByRole('button',{name:'列出第三方应用'}))
  expect(await screen.findByRole('status')).toHaveTextContent('应用名称暂不可用，请刷新')
  expect(screen.getByRole('option',{name:'com.example.shop'})).toBeInTheDocument()
 })
})
