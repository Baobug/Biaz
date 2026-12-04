import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import App from './App'
import OverviewPage, {type OverviewData} from './OverviewPage'
import {emptyState} from './types'
const json=(body:unknown)=>({ok:true,status:200,json:async()=>body}) as Response
const projects=[{id:'a',name:'项目 A',description:'',scope:[],created_at:'2026-10-19T00:00:00Z'},{id:'b',name:'项目 B',description:'',scope:[],created_at:'2026-10-19T00:00:00Z'}]
const state={...emptyState,projects,samples:projects.map(p=>({id:p.id,name:`${p.name}.apk`,project_id:p.id,platform:'android',size:128,sha256:'synthetic',created_at:p.created_at})),knowledge:projects.map(p=>({id:p.id,project_id:p.id,task_id:'source',title:`${p.name}经验`,category:'移动',topic:'审计',content:'合成知识',created_at:p.created_at}))}
describe('global catalogs and navigation',()=>{
 for(const [page,heading] of [['overview','工作总览'],['queue','执行队列'],['guard','护栏审计'],['audit','日志审计'],['samples','样本库'],['knowledge','知识库'],['devices','设备与模拟器'],['store','应用商店']]){
  it(`${page} ignores remembered project and task filters`,async()=>{
   history.replaceState(null,'',`/?project=a&task=old#${page}`)
   const fetcher=vi.fn(async(path:string)=>json(path==='/api/projects'?{projects}:path==='/api/queue/tasks'?{revision:0,running:[],waiting:[],available:[]}:path==='/api/devices'?{devices:[],adb_available:true,updated_at:''}:path==='/api/devices/local-emulators'?{available:true,emulators:[]}:path==='/api/appstore/downloads'?{jobs:[]}:path==='/api/resources'?[]:state));vi.stubGlobal('fetch',fetcher)
   render(<App/>);await screen.findByRole('heading',{name:heading});expect(screen.queryByLabelText('当前项目')).not.toBeInTheDocument();expect(screen.queryByLabelText('当前任务')).not.toBeInTheDocument()
   expect(fetcher.mock.calls.some(([path])=>path==='/api/state')).toBe(true);expect(fetcher.mock.calls.some(([path])=>path.startsWith('/api/state?'))).toBe(false)
   if(page==='samples'){expect(screen.getByText('项目 A.apk')).toBeInTheDocument();expect(screen.getByText('项目 B.apk')).toBeInTheDocument()}
   if(page==='knowledge'){expect(screen.getByText('项目 A经验')).toBeInTheDocument();expect(screen.getByText('项目 B经验')).toBeInTheDocument()}
   await waitFor(()=>expect(location.search).not.toContain('project='))
  })
 }
 it('labels per-finding dynamic records and keeps simulation separate',async()=>{
  const data:OverviewData={tasks:{total:3,running:1,queued:1,completed:1},findings:2,confirmed:0,dynamic_tested:1,pending:1,simulated:1,knowledge:2,severity:{high:1,medium:1},recent_tasks:[],activity:[],recent_findings:[{id:'actual',title:'访问控制候选',severity:'high',verdict:'unverified',description:'需复核',evidence_ids:['proof'],task_id:'a1',task_name:'A1',project_id:'a',project_name:'项目 A',mode:'native',dynamic_status:'performed',created_at:''},{id:'sim',title:'模拟记录',severity:'medium',verdict:'verified_simulation',description:'合成记录',evidence_ids:[],task_id:'b1',task_name:'B1',project_id:'b',project_name:'项目 B',mode:'simulation',dynamic_status:'simulated',created_at:''}]}
  vi.stubGlobal('fetch',vi.fn(async()=>json(data)));const open=vi.fn();render(<OverviewPage action={<button>创建任务</button>} onOpenTask={open} onQueue={vi.fn()} onProject={vi.fn()}/>)
  await screen.findByText('访问控制候选');expect(screen.getByText('已动态验证 · 待复核')).toBeInTheDocument();expect(screen.getByText('模拟验证')).toBeInTheDocument();expect(screen.getByText(/另有 1 条模拟发现/)).toBeInTheDocument()
  fireEvent.change(screen.getByLabelText('验证状态筛选'),{target:{value:'dynamic'}});expect(screen.queryByText('模拟记录')).not.toBeInTheDocument();fireEvent.click(screen.getByText('访问控制候选'));expect(open).toHaveBeenCalledWith('a1','a')
  const metric=screen.getByRole('group',{name:'漏洞发现'});expect(within(metric).getByText('2')).toBeInTheDocument()
 })
})
