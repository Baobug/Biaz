import { act,fireEvent, render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import TaskCapturePicker from './TaskCapturePicker'

const device = { serial: 'emulator-5554', platform: 'android' as const, state: 'online' as const, model: 'Pixel Demo', android_version: '16', emulator: true, root_status: 'shell' as const, registered: true }
const response = (value: unknown, status = 200) => ({ ok: status < 400, status, json: async () => value }) as Response

function baseJob(overrides: Partial<Record<string, unknown>> = {}) {
  return { id: 'capture-1', serial: 'emulator-5554', package: 'com.example.app', status: 'running', files: [], warnings: [], created_at: '2026-10-21T00:00:00Z', ...overrides }
}

describe('task capture picker', () => {
  it('polls on a bounded interval and stops after unmount',async()=>{
    vi.useFakeTimers()
    const fetchMock=vi.fn(async(path:string,init?:RequestInit)=>path.includes('/packages')?response({serial:'emulator-5554',packages:['com.example.app']}):path==='/api/resources'&&init?.method==='POST'?response(baseJob(),202):response([{...baseJob()}]))
    vi.stubGlobal('fetch',fetchMock)
    const view=render(<TaskCapturePicker projectId="p1" serial="emulator-5554"/>)
    await act(async()=>fireEvent.click(screen.getByRole('button',{name:'列出第三方应用'})))
    fireEvent.click(screen.getByRole('option',{name:'com.example.app'}))
    await act(async()=>fireEvent.click(screen.getByRole('button',{name:'采集 APK 并入库'})))
    const polls=()=>fetchMock.mock.calls.filter(([path])=>path.startsWith('/api/resources?')).length
    expect(polls()).toBe(1)
    await act(async()=>vi.advanceTimersByTimeAsync(1999))
    expect(polls()).toBe(1)
    await act(async()=>vi.advanceTimersByTimeAsync(1))
    expect(polls()).toBe(2)
    view.unmount()
    await act(async()=>vi.advanceTimersByTimeAsync(8000))
    expect(polls()).toBe(2)
  })

  it('ignores an old capture after switching away and back to the same device',async()=>{
    let finishOld:(response:Response)=>void=()=>{}
    let posts=0
    vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
      if(path.includes('/packages'))return response({serial:path.split('/')[3],packages:['com.example.app']})
      if(path==='/api/resources'&&init?.method==='POST'){
        if(++posts===1)return await new Promise<Response>(resolve=>{finishOld=resolve})
        return response(baseJob({id:'new',package:'com.current.app',status:'completed'}),202)
      }
      return response([])
    }))
    const view=render(<TaskCapturePicker projectId="p1" serial="a"/>)
    fireEvent.click(screen.getByRole('button',{name:'列出第三方应用'}));await screen.findByRole('option',{name:'com.example.app'})
    fireEvent.click(screen.getByRole('option',{name:'com.example.app'}));fireEvent.click(screen.getByRole('button',{name:'采集 APK 并入库'}))
    view.rerender(<TaskCapturePicker projectId="p1" serial="b"/>);view.rerender(<TaskCapturePicker projectId="p1" serial="a"/>)
    fireEvent.click(screen.getByRole('button',{name:'列出第三方应用'}));await screen.findByRole('option',{name:'com.example.app'})
    fireEvent.click(screen.getByRole('option',{name:'com.example.app'}));fireEvent.click(screen.getByRole('button',{name:'采集 APK 并入库'}));await screen.findByText('com.current.app')
    await act(async()=>finishOld(response(baseJob({package:'com.stale.app',status:'completed'}),202)))
    expect(screen.queryByText('com.stale.app')).not.toBeInTheDocument();expect(screen.getByText('com.current.app')).toBeInTheDocument()
  })

  it('shows polling failures and lets the user retry without starting another capture',async()=>{
    let polls=0
    const fetchMock=vi.fn(async(path:string,init?:RequestInit)=>{
      if(path.includes('/packages'))return response({serial:'emulator-5554',packages:['com.example.app']})
      if(path==='/api/resources'&&init?.method==='POST')return response(baseJob(),202)
      if(path.startsWith('/api/resources?'))return ++polls===1?response({error:'状态读取失败'},502):response([baseJob({status:'completed'})])
      return response([])
    });vi.stubGlobal('fetch',fetchMock)
    render(<TaskCapturePicker projectId="p1" serial="emulator-5554"/>)
    fireEvent.click(screen.getByRole('button',{name:'列出第三方应用'}));await screen.findByRole('option',{name:'com.example.app'})
    fireEvent.click(screen.getByRole('option',{name:'com.example.app'}));fireEvent.click(screen.getByRole('button',{name:'采集 APK 并入库'}));await screen.findByText('状态读取失败')
    fireEvent.click(screen.getByRole('button',{name:'重试'}));await screen.findByText('已完成')
    expect(fetchMock.mock.calls.filter(([path,init])=>path==='/api/resources'&&init?.method==='POST')).toHaveLength(1)
  })
  it('does not submit the surrounding task form or apply a stale package response',async()=>{
    let resolveOld:(value:Response)=>void=()=>{}
    const submit=vi.fn((event:React.FormEvent)=>event.preventDefault())
    vi.stubGlobal('fetch',vi.fn(async(path:string)=>path.includes('/old/')?await new Promise<Response>(resolve=>{resolveOld=resolve}):response({serial:'new',packages:['com.new.app']})))
    const tree=(serial:string)=><form onSubmit={submit}><TaskCapturePicker projectId="p1" serial={serial} module="reverse"/></form>
    const view=render(tree('old'));fireEvent.click(screen.getByRole('button',{name:'列出第三方应用'}));expect(submit).not.toHaveBeenCalled()
    view.rerender(tree('new'));fireEvent.click(screen.getByRole('button',{name:'列出第三方应用'}));await screen.findByRole('option',{name:'com.new.app'})
    await act(async()=>resolveOld(response({serial:'old',packages:['com.old.app']})))
    expect(screen.queryByRole('option',{name:'com.old.app'})).not.toBeInTheDocument();expect(screen.getByRole('option',{name:'com.new.app'})).toBeInTheDocument()
  })
  it('lists packages, captures the selected APK and offers it as the entry', async () => {
    const jobs: Record<string, unknown>[] = []
    const fetchMock = vi.fn(async (path: string, init?: RequestInit) => {
      if (path === '/api/devices') return response({ adb_available: true, devices: [device], updated_at: '' })
      if (path === '/api/devices/emulator-5554/packages') return response({ serial: 'emulator-5554', packages: ['com.example.app', 'com.other.pkg'] })
      if (path === '/api/resources' && init?.method === 'POST') {
        const job = baseJob()
        jobs.push(job)
        return response(job, 202)
      }
      if (path.startsWith('/api/resources?')) {
        return response(jobs.map(job => ({ ...job, status: 'completed', files: [{ id: 'f1', name: 'base.apk', kind: 'apk', size: 2048, sha256: 'abc', sample_id: 'sample-9' }] })))
      }
      return response({})
    })
    vi.stubGlobal('fetch', fetchMock)
    const onPick = vi.fn()
    render(<TaskCapturePicker projectId="p1" serial="emulator-5554" module="reverse" onPick={onPick}/>)
    expect(screen.getByText(/使用设备 emulator-5554/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '列出第三方应用' }))
    await screen.findByRole('option', { name: /com\.example\.app/ })
    fireEvent.click(screen.getByRole('option', { name: /com\.example\.app/ }))
    fireEvent.click(screen.getByRole('button', { name: '采集 APK 并入库' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/resources', expect.objectContaining({ method: 'POST', body: JSON.stringify({ project_id: 'p1', serial: 'emulator-5554', package: 'com.example.app', apks: true, logs: false }) })))
    await screen.findByText('已完成')
    fireEvent.click(screen.getByRole('button', { name: '用作入口' }))
    await waitFor(() => expect(onPick).toHaveBeenCalledWith('sample:sample-9'))
  })

  it('surfaces backend capture conflicts verbatim', async () => {
    const fetchMock = vi.fn(async (path: string, init?: RequestInit) => {
      if (path === '/api/devices') return response({ adb_available: true, devices: [device], updated_at: '' })
      if (path === '/api/devices/emulator-5554/packages') return response({ serial: 'emulator-5554', packages: ['com.example.app'] })
      if (path === '/api/resources' && init?.method === 'POST') return response({ error: '该设备已有资源采集任务' }, 409)
      return response([])
    })
    vi.stubGlobal('fetch', fetchMock)
    render(<TaskCapturePicker projectId="p1" serial="emulator-5554" module="reverse" onPick={vi.fn()}/>)
    fireEvent.click(screen.getByRole('button', { name: '列出第三方应用' }))
    await screen.findByRole('option', { name: /com\.example\.app/ })
    fireEvent.click(screen.getByRole('option', { name: /com\.example\.app/ }))
    fireEvent.click(screen.getByRole('button', { name: '采集 APK 并入库' }))
    await screen.findByText('该设备已有资源采集任务')
  })

  it('offers backend captures as the task sample', async () => {
    const jobs: Record<string, unknown>[] = []
    const fetchMock = vi.fn(async (path: string, init?: RequestInit) => {
      if (path === '/api/devices') return response({ adb_available: true, devices: [device], updated_at: '' })
      if (path === '/api/devices/emulator-5554/packages') return response({ serial: 'emulator-5554', packages: ['com.example.app'] })
      if (path === '/api/resources' && init?.method === 'POST') {
        const job = baseJob()
        jobs.push(job)
        return response(job, 202)
      }
      if (path.startsWith('/api/resources?')) {
        return response(jobs.map(job => ({ ...job, status: 'completed', files: [{ id: 'f1', name: 'base.apk', kind: 'apk', size: 2048, sha256: 'abc', sample_id: 'sample-9' }] })))
      }
      return response({})
    })
    vi.stubGlobal('fetch', fetchMock)
    const onPick = vi.fn()
    render(<TaskCapturePicker projectId="p1" serial="emulator-5554" module="backend" onPick={onPick}/>)
    expect(screen.getByText(/可选操作 · 按需读取应用并采集安装包/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '列出第三方应用' }))
    await screen.findByRole('option', { name: /com\.example\.app/ })
    fireEvent.click(screen.getByRole('option', { name: /com\.example\.app/ }))
    fireEvent.click(screen.getByRole('button', { name: '采集 APK 并入库' }))
    await screen.findByText('已完成')
    fireEvent.click(screen.getByRole('button', { name: '用作测试样本' }))
    await waitFor(() => expect(onPick).toHaveBeenCalledWith('sample:sample-9'))
  })
})
