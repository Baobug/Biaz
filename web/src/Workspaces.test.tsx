import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import App from './App'
import QueuePage, { type QueueEntry, type QueueState } from './QueuePage'
import ProjectManager from './ProjectManager'
import { emptyState, type Project, type State, type Task } from './types'

const a: Project = { device_serial:'emulator-5554', id:'a',name:'项目 A',description:'',scope:[],created_at:'2026-10-19T00:00:00Z' }
const b: Project = { ...a,id:'b',name:'项目 B' }
const response=(value:unknown,status=200)=>({ok:status<400,status,json:async()=>value}) as Response
function task(id:string,pid:string):Task{return {id,project_id:pid,name:`任务 ${id}`,module:'backend',entry:'https://synthetic.example.test',goal:'模拟验证',status:'draft',mode:'simulation',graph_version:1,nodes:[],events:[],evidence:[],findings:[],messages:[],report:'',created_at:a.created_at,updated_at:a.created_at}}
function entry(id:string,pid:string):QueueEntry{return {id,project_id:pid,task_id:id,modules:[{module:'backend',status:'queued'}],status:'queued',project_name:`项目 ${pid}`,task_name:`任务 ${id}`}}

describe('project workspaces and module queue',()=>{
  it('creates a project with an intentionally empty target range',async()=>{
    const fetchMock=vi.fn(async(path:string,init?:RequestInit)=>path==='/api/projects'&&init?.method ? response(a,201) : response(path==='/api/devices'?{devices:[{serial:'emulator-5554',registered:true,state:'online'}]}:path==='/api/projects'?{projects:[]}:emptyState))
    vi.stubGlobal('fetch',fetchMock);render(<App/>);await screen.findByRole('heading',{name:'工作总览'})
    fireEvent.click(screen.getByRole('button',{name:'创建项目'}));const modal=within(screen.getByRole('dialog'));fireEvent.change(modal.getByLabelText('项目名称'),{target:{value:'无范围项目'}})
    expect(modal.getByLabelText(/授权范围/)).not.toBeRequired();await waitFor(()=>expect(modal.getByLabelText('项目执行设备 / 模拟器')).toBeEnabled());fireEvent.change(modal.getByLabelText('项目执行设备 / 模拟器'),{target:{value:'emulator-5554'}});fireEvent.click(modal.getByRole('button',{name:'创建项目'}))
    await waitFor(()=>expect(fetchMock).toHaveBeenCalledWith('/api/projects',expect.objectContaining({body:JSON.stringify({name:'无范围项目',description:'',device_serial:'emulator-5554',scope:[]})})))
  })
  it('switches project and task context without showing another project intelligence',async()=>{
    window.location.hash='#intelligence'
    const state:State={...emptyState,projects:[a,b],tasks:[task('a1','a'),task('b1','b'),task('b2','b')],intelligence:[['a','a1','A材料'],['b','b1','B1材料'],['b','b2','B2材料']].map(([pid,tid,source])=>({id:source,project_id:pid,task_id:tid,type:'url',value:`https://${source}.example.test`,source,masked:false,scope_status:'in_scope',created_at:a.created_at}))}
    const fetchMock=vi.fn(async(path:string)=>response(path==='/api/projects'?{projects:state.projects}:state));vi.stubGlobal('fetch',fetchMock);render(<App/>)
    await screen.findByText(/来源：A材料/);expect(screen.queryByText(/来源：B1材料/)).not.toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('当前项目'),{target:{value:'b'}})
    await screen.findByText(/来源：B1材料/);expect(screen.queryByText(/来源：A材料/)).not.toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('当前任务'),{target:{value:'b1'}})
    await waitFor(()=>expect(fetchMock).toHaveBeenCalledWith('/api/state?project_id=b&task_id=b1',expect.anything()))
    expect(screen.queryByText(/来源：B2材料/)).not.toBeInTheDocument()
  })
  it('edits a project and preserves explicit unrestricted scope',async()=>{
    const changed=vi.fn(async()=>{}),fetchMock=vi.fn(async(path:string)=>path==='/api/devices'?response({adb_available:true,devices:[],updated_at:''}):response({...a,name:'新项目名称'}));vi.stubGlobal('fetch',fetchMock)
    render(<ProjectManager projects={[a]} currentProjectId="a" onSelect={vi.fn()} onCreate={vi.fn()} onCreateTask={vi.fn()} onChanged={changed} onDeleted={vi.fn()}/>)
    fireEvent.click(screen.getByRole('button',{name:'编辑'}));const dialog=within(screen.getByRole('dialog'));fireEvent.change(dialog.getByLabelText('项目名称'),{target:{value:'新项目名称'}});fireEvent.click(dialog.getByRole('button',{name:'保存项目'}))
    await waitFor(()=>expect(fetchMock).toHaveBeenCalledWith('/api/projects/a',expect.objectContaining({method:'PUT',body:JSON.stringify({name:'新项目名称',description:'',scope:[],device_serial:'emulator-5554'})})))
    await waitFor(()=>expect(changed).toHaveBeenCalledTimes(1))
  })
  it('sets a default capture device in the project editor',async()=>{
    const withDevice={...a,device_serial:'emulator-5554'}
    const changed=vi.fn(async()=>{}),fetchMock=vi.fn(async(path:string)=>path==='/api/devices'?response({adb_available:true,devices:[{serial:'emulator-5554',platform:'android',state:'online',model:'Pixel Demo',android_version:'16',emulator:true,root_status:'shell',registered:true},{serial:'phone-1',platform:'android',state:'offline',model:'Phone',android_version:'',emulator:false,root_status:'unknown',registered:true}],updated_at:''}):response(withDevice));vi.stubGlobal('fetch',fetchMock)
    render(<ProjectManager projects={[withDevice]} currentProjectId="a" onSelect={vi.fn()} onCreate={vi.fn()} onCreateTask={vi.fn()} onChanged={changed} onDeleted={vi.fn()}/>)
    fireEvent.click(screen.getByRole('button',{name:'编辑'}));const dialog=within(screen.getByRole('dialog'))
    await waitFor(()=>expect(dialog.getByLabelText(/项目执行设备/)).toHaveValue('emulator-5554'))
    fireEvent.change(dialog.getByLabelText(/项目执行设备/),{target:{value:'phone-1'}})
    fireEvent.click(dialog.getByRole('button',{name:'保存项目'}))
    await waitFor(()=>expect(fetchMock).toHaveBeenCalledWith('/api/projects/a',expect.objectContaining({method:'PUT',body:JSON.stringify({name:'项目 A',description:'',scope:[],device_serial:'phone-1'})})))
  })
  it('offers project deletion after confirmation without archive controls',async()=>{
    const changed=vi.fn(async()=>{}),deleted=vi.fn(),fetchMock=vi.fn(async()=>response({deleted:true}));vi.stubGlobal('fetch',fetchMock)
    render(<ProjectManager projects={[a]} currentProjectId="a" onSelect={vi.fn()} onCreate={vi.fn()} onCreateTask={vi.fn()} onChanged={changed} onDeleted={deleted}/>)
    expect(screen.queryByRole('button',{name:'归档'})).not.toBeInTheDocument()
    expect(screen.queryByRole('button',{name:'恢复项目'})).not.toBeInTheDocument()
    expect(screen.getByRole('button',{name:'创建任务'})).toBeEnabled()
    fireEvent.click(screen.getByRole('button',{name:'删除'}))
    expect(fetchMock).not.toHaveBeenCalled()
    const dialog=within(screen.getByRole('dialog'))
    expect(dialog.getByText(/全局样本、知识/)).toBeInTheDocument()
    fireEvent.click(dialog.getByRole('button',{name:'取消'}))
    expect(fetchMock).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button',{name:'删除'}))
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button',{name:'删除项目与记录'}))
    await waitFor(()=>expect(fetchMock).toHaveBeenCalledWith('/api/projects/a',expect.objectContaining({method:'DELETE'})))
    await waitFor(()=>expect(deleted).toHaveBeenCalledWith('a'))
  })
  it('persists cross-project order through the visual queue and leaves running tasks fixed',async()=>{
    let state:QueueState={revision:7,layout_supported:true,running:[{...entry('active','a'),status:'running'}],waiting:[entry('b','b'),entry('c','c')],available:[{...entry('new','d'),status:'draft'}]}
    const fetchMock=vi.fn(async(path:string,init?:RequestInit)=>{
      if(path==='/api/queue/tasks/layout'){const stages=JSON.parse(String(init?.body)).stages as string[][],byId=new Map([...state.waiting,...state.available].map(task=>[task.id,task]));state={...state,revision:state.revision+1,dispatch_paused:true,waiting:stages.flatMap((ids,index)=>ids.map(id=>({...byId.get(id)!,status:'queued',scheduling:{plan_id:'layout',mode:'mixed',stage:index+1}}))),available:state.available.filter(task=>!stages.flat().includes(task.id))}}
      return response(state)
    })
    vi.stubGlobal('fetch',fetchMock);const {container}=render(<QueuePage onOpenTask={vi.fn()}/>);await screen.findByRole('button',{name:'查看任务摘要 任务 c'})
    const from=container.querySelector('[data-queue-target="c"]')!,to=container.querySelector('[data-drop-insert="0"]')!,dataTransfer={setData:vi.fn(),effectAllowed:'move'}
    fireEvent.dragStart(from,{dataTransfer});fireEvent.dragOver(to,{dataTransfer});fireEvent.drop(to,{dataTransfer})
    await waitFor(()=>expect(fetchMock).toHaveBeenCalledWith('/api/queue/tasks/layout',expect.objectContaining({method:'PUT',body:JSON.stringify({revision:7,stages:[['c'],['b']]})})))
    const active=container.querySelector('.queue-stage.is-running [data-queue-target="active"]');expect(active).not.toBeNull();expect(active).not.toHaveAttribute('draggable','true')
    fireEvent.click(screen.getByRole('button',{name:'查看任务摘要 任务 new'}));fireEvent.click(screen.getByRole('button',{name:'加入队列'}))
    await waitFor(()=>expect(fetchMock).toHaveBeenCalledWith('/api/queue/tasks/layout',expect.objectContaining({body:JSON.stringify({revision:8,stages:[['c'],['b'],['new']]})})))
  })
  it('keeps a stale queue conflict visible after refreshing instead of pretending success',async()=>{
    const state:QueueState={revision:4,layout_supported:true,running:[],waiting:[entry('b','b'),entry('c','c')],available:[]}
    vi.stubGlobal('fetch',vi.fn(async(path:string)=>path==='/api/queue/tasks/layout'?response({error:'执行进度已变化，请重试'},409):response(state)))
    render(<QueuePage onOpenTask={vi.fn()}/>);fireEvent.click(await screen.findByRole('button',{name:'查看任务摘要 任务 c'}));fireEvent.click(screen.getByRole('button',{name:'上移 任务 c'}));await screen.findByRole('alert');expect(screen.getByRole('alert')).toHaveTextContent('执行进度已变化')
  })
})
