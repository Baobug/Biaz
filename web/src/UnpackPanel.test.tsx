import {fireEvent,render,screen,waitFor} from '@testing-library/react'
import {afterEach,beforeEach,describe,expect,it,vi} from 'vitest'
import UnpackPanel,{type UnpackMutate} from './UnpackPanel'
import type {Task} from './types'

const task:Task={packing_review:'发现 libjiagu.so（文件名为线索）',id:'t',project_id:'p',name:'packed',module:'reverse',entry:'sample:s',goal:'unpack',status:'paused',mode:'native',graph_version:1,nodes:[],events:[],evidence:[],findings:[],report:'',messages:[],created_at:'',updated_at:''}

function stubEmulators(body:unknown){
  const fetcher=vi.fn(async()=>new Response(JSON.stringify(body),{status:200,headers:{'Content-Type':'application/json'}}))
  vi.stubGlobal('fetch',fetcher)
  return fetcher
}

function mutateMock(){return vi.fn(async()=>undefined) as unknown as UnpackMutate}

beforeEach(()=>{stubEmulators({available:true,emulators:[{name:'Pixel_API_35',running:false}]})})
afterEach(()=>{vi.unstubAllGlobals();vi.restoreAllMocks()})

describe('unpack panel',()=>{
  it('offers unpack decisions and posts the selected strategy',async()=>{
    const mutate=mutateMock()
    render(<UnpackPanel task={task} busy="" mutate={mutate} onReviewOriginal={()=>{}}/>)
    expect(screen.getByText('发现疑似加固标记，任务尚未入队')).toBeInTheDocument()
    const existing=screen.getByRole('button',{name:'用本机模拟器脱壳'})
    await waitFor(()=>expect(existing).toBeEnabled())
    fireEvent.click(existing)
    expect(mutate).toHaveBeenCalledWith('unpack-t','/api/tasks/t/unpack',{strategy:'existing'},expect.stringContaining('本机模拟器'))
    fireEvent.click(screen.getByRole('button',{name:'新建模拟器并脱壳'}))
    expect(mutate).toHaveBeenCalledWith('unpack-t','/api/tasks/t/unpack',{strategy:'new'},expect.stringContaining('新建模拟器'))
    fireEvent.click(screen.getByRole('button',{name:'不脱壳，继续审查原包'}))
  })

  it('disables the local emulator choice when no AVD exists',async()=>{
    stubEmulators({available:true,emulators:[]})
    render(<UnpackPanel task={task} busy="" mutate={mutateMock()} onReviewOriginal={()=>{}}/>)
    await waitFor(()=>expect(screen.getByText('本机未发现可用 AVD，请改用新建模拟器。')).toBeInTheDocument())
    expect(screen.getByRole('button',{name:'用本机模拟器脱壳'})).toBeDisabled()
    expect(screen.getByRole('button',{name:'新建模拟器并脱壳'})).toBeEnabled()
  })

  it('keeps all decisions after a failure and shows the reason',()=>{
    render(<UnpackPanel task={{...task,unpack:{id:'u',strategy:'existing',status:'failed',error:'本机未发现 AVD'}}} busy="" mutate={mutateMock()} onReviewOriginal={()=>{}}/>)
    expect(screen.getByText(/上次脱壳失败：本机未发现 AVD/)).toBeInTheDocument()
    expect(screen.getByRole('button',{name:'不脱壳，继续审查原包'})).toBeEnabled()
    expect(screen.getByRole('button',{name:'新建模拟器并脱壳'})).toBeEnabled()
  })

  it('shows progress and can cancel an active unpack',()=>{
    const mutate=mutateMock()
    render(<UnpackPanel task={{...task,unpack:{id:'u',strategy:'new',status:'provisioning',stage:'下载系统镜像',sdk_job_id:'job-1'}}} busy="" mutate={mutate} onReviewOriginal={()=>{}}/>)
    expect(screen.getByText(/正在脱壳 · 准备模拟器/)).toBeInTheDocument()
    expect(screen.getByText(/下载系统镜像/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button',{name:'取消脱壳'}))
    expect(mutate).toHaveBeenCalledWith('unpack-cancel-t','/api/tasks/t/unpack/cancel',{},expect.any(String))
  })

  it('reports the unpacked artifact and keeps dynamic install on the original',()=>{
    render(<UnpackPanel task={{...task,packing_review:'',status:'running',unpack:{id:'u',strategy:'existing',status:'completed',method:'zero_injection',artifact_sample_id:'sample-9',dex_files:['classes.dex','classes2.dex'],class_count:1234}}} busy="" mutate={mutateMock()} onReviewOriginal={()=>{}}/>)
    expect(screen.getByText(/脱壳完成 · 零注入内存 Dump/)).toBeInTheDocument()
    expect(screen.getByText(/sample:sample-9/)).toBeInTheDocument()
    expect(screen.getByText(/动态安装与流量验证仍使用原包/)).toBeInTheDocument()
  })
})
