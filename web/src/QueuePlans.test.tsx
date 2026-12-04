import {fireEvent,render,screen,waitFor,within} from '@testing-library/react'
import {expect,it,vi} from 'vitest'
import QueuePage,{type QueueEntry,type QueueState} from './QueuePage'

const entry=(id:string,device:string):QueueEntry=>({id,task_id:id,project_id:'p',project_name:'合成项目',task_name:`任务 ${id}`,device_serial:device,status:'available',modules:[{module:'backend',status:'draft'}],task_summary:{status:'draft',goal:`只读校验 ${id}`,summary:'等待执行',updated_at:'2026-10-27T12:00:00Z',completed_nodes:0,total_nodes:4,findings:0}})
const initial:QueueState={revision:7,scheduling_supported:true,layout_supported:true,dispatch_paused:false,running:[],waiting:[],available:[entry('A','same-device'),entry('B','same-device'),entry('C','other-device')]}
const response=(body:unknown,status=200)=>({ok:status<400,status,json:async()=>body}) as Response
function setup(value=initial,conflict=false){
 let queue=structuredClone(value)
 const fetcher=vi.fn(async(path:string,init?:RequestInit)=>{
  if(path==='/api/queue/tasks')return response(structuredClone(queue))
  if(path==='/api/queue/tasks/layout'){
   if(conflict){queue.revision++;return response({error:'队列已变化，请刷新后重试'},409)}
   const {stages}=JSON.parse(String(init?.body)) as {stages:string[][]}
   const byId=new Map([...queue.waiting,...queue.available].map(task=>[task.task_id,task]))
   queue={...queue,revision:queue.revision+1,dispatch_paused:true,waiting:stages.flatMap((ids,index)=>ids.map(id=>({...byId.get(id)!,status:'queued',scheduling:{plan_id:'test-plan',mode:'mixed',stage:index+1}}))),available:queue.available.filter(task=>!stages.flat().includes(task.task_id))}
   return response(structuredClone(queue))
  }
  if(path==='/api/queue/tasks/dequeue'){
   if(conflict){queue.revision++;return response({error:'队列已变化，请刷新后重试'},409)}
   const ids=JSON.parse(String(init?.body)).task_ids as string[],removed=queue.waiting.filter(task=>ids.includes(task.task_id))
   queue={...queue,revision:queue.revision+1,dispatch_paused:true,waiting:queue.waiting.filter(task=>!ids.includes(task.task_id)),available:[...queue.available,...removed.map(task=>({...task,status:'available',scheduling:undefined,task_summary:task.task_summary?{...task.task_summary,status:'paused'}:undefined}))]}
   return response(structuredClone(queue))
  }
  if(path==='/api/queue/tasks/start'){queue={...queue,revision:queue.revision+1,dispatch_paused:false};return response(structuredClone(queue))}
  throw new Error(`unexpected API ${path}`)
 })
 vi.stubGlobal('fetch',fetcher);const view=render(<QueuePage onOpenTask={vi.fn()}/>);return{fetcher,...view}
}
function dragDrop(container:HTMLElement,source:string,target:Element){
 const from=container.querySelector(`[data-queue-target="${source}"]`)!,dataTransfer={setData:vi.fn(),effectAllowed:'move'}
 fireEvent.dragStart(from,{dataTransfer});fireEvent.dragOver(target,{dataTransfer});fireEvent.drop(target,{dataTransfer})
}
const layoutCalls=(fetcher:ReturnType<typeof setup>['fetcher'])=>fetcher.mock.calls.filter(([path])=>path==='/api/queue/tasks/layout')

it('drops one available task onto another to form a folder, then extracts it into a serial slot',async()=>{
 const {fetcher,container}=setup();await screen.findByRole('button',{name:'查看任务摘要 任务 C'})
 dragDrop(container,'A',container.querySelector('[data-queue-target="C"]')!)
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/queue/tasks/layout',expect.objectContaining({method:'PUT',body:JSON.stringify({revision:7,stages:[['C','A']]})})))
 const folder=await screen.findByRole('region',{name:'并行组 1'});expect(within(folder).getAllByRole('button',{name:/查看任务摘要/})).toHaveLength(2)
 expect(fetcher.mock.calls.some(([path])=>path.endsWith('/start')||path.endsWith('/enqueue'))).toBe(false)
 dragDrop(container,'A',container.querySelector('[data-drop-insert="1"]')!)
 await waitFor(()=>expect(layoutCalls(fetcher)).toHaveLength(2));expect(JSON.parse(String(layoutCalls(fetcher)[1][1]?.body))).toEqual({revision:8,stages:[['C'],['A']]})
 await waitFor(()=>expect(screen.queryByRole('region',{name:/并行组/})).not.toBeInTheDocument())
 fireEvent.click(screen.getByRole('button',{name:'开始执行'}));await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/queue/tasks/start',expect.objectContaining({body:JSON.stringify({revision:9})})))
})
it('rejects a same-device merge before making a write request',async()=>{
 const {fetcher,container}=setup();await screen.findByRole('button',{name:'查看任务摘要 任务 B'})
 dragDrop(container,'A',container.querySelector('[data-queue-target="B"]')!)
 expect(screen.getByRole('alert')).toHaveTextContent('same-device');expect(layoutCalls(fetcher)).toHaveLength(0);expect(screen.queryByRole('region',{name:/并行组/})).not.toBeInTheDocument()
})
it('supports grouping and extracting through keyboard-accessible summary actions',async()=>{
 const {fetcher}=setup();fireEvent.click(await screen.findByRole('button',{name:'查看任务摘要 任务 A'}))
 expect(within(screen.getByRole('complementary',{name:'任务情况'})).getByText('只读校验 A')).toBeVisible()
 fireEvent.change(screen.getByRole('combobox',{name:'选择要合并的任务'}),{target:{value:'C'}});fireEvent.click(screen.getByRole('button',{name:'合并为并行组'}))
 await screen.findByRole('region',{name:'并行组 1'});fireEvent.click(screen.getByRole('button',{name:'下移 任务 A'}))
 await waitFor(()=>expect(layoutCalls(fetcher)).toHaveLength(2));expect(JSON.parse(String(layoutCalls(fetcher)[1][1]?.body)).stages).toEqual([['C'],['A']])
})
it('moves an entire parallel folder without splitting its members',async()=>{
 const a=entry('A','a'),b=entry('B','b'),c=entry('C','c'),waiting=[a,b,c].map((task,index)=>({...task,status:'queued',scheduling:{plan_id:'old',mode:'mixed',stage:index<2?1:2}}))
 const {fetcher,container}=setup({...initial,available:[],waiting});const handle=await screen.findByRole('button',{name:'拖动整个并行组 1'}),target=container.querySelector('[data-drop-insert="2"]')!,dataTransfer={setData:vi.fn(),effectAllowed:'move'}
 fireEvent.dragStart(handle,{dataTransfer});fireEvent.dragOver(target,{dataTransfer});fireEvent.drop(target,{dataTransfer})
 await waitFor(()=>expect(layoutCalls(fetcher)).toHaveLength(1));expect(JSON.parse(String(layoutCalls(fetcher)[0][1]?.body)).stages).toEqual([['C'],['A','B']])
 expect(await screen.findByRole('region',{name:'并行组 2'})).toBeInTheDocument()
})
it('keeps a rejected revision visible and never shows an uncommitted folder',async()=>{
 const {fetcher,container}=setup(initial,true);await screen.findByRole('button',{name:'查看任务摘要 任务 C'});dragDrop(container,'A',container.querySelector('[data-queue-target="C"]')!)
 expect(await screen.findByRole('alert')).toHaveTextContent('队列已变化');await waitFor(()=>expect(fetcher.mock.calls.filter(([path])=>path==='/api/queue/tasks')).toHaveLength(2))
 expect(screen.queryByRole('region',{name:/并行组/})).not.toBeInTheDocument();expect(screen.getByRole('alert')).toHaveTextContent('队列已变化')
})
it('supports touch dragging on the handle and cancels a gesture without writing',async()=>{
 const {fetcher,container}=setup();const handle=await screen.findByRole('button',{name:'拖动 任务 A'}),target=container.querySelector('[data-queue-target="C"]')!
 const previous=document.elementFromPoint;Object.defineProperty(document,'elementFromPoint',{configurable:true,value:()=>target})
 try{
  fireEvent.pointerDown(handle,{pointerType:'touch',pointerId:1});fireEvent.pointerMove(handle,{pointerType:'touch',pointerId:1});fireEvent.pointerUp(handle,{pointerType:'touch',pointerId:1})
  await screen.findByRole('region',{name:'并行组 1'});expect(layoutCalls(fetcher)).toHaveLength(1)
  const next=screen.getByRole('button',{name:'拖动 任务 B'});fireEvent.pointerDown(next,{pointerType:'touch',pointerId:2});fireEvent.pointerCancel(next,{pointerType:'touch',pointerId:2});expect(layoutCalls(fetcher)).toHaveLength(1)
 }finally{Object.defineProperty(document,'elementFromPoint',{configurable:true,value:previous})}
})

it('returns a queued member to an empty shelf and collapses the remaining parallel group',async()=>{
 const a=entry('A','a'),c=entry('C','c'),waiting=[a,c].map(task=>({...task,status:'queued',scheduling:{plan_id:'old',mode:'parallel',stage:1}}))
 const {fetcher,container}=setup({...initial,waiting,available:[]});await screen.findByRole('region',{name:'并行组 1'})
 dragDrop(container,'A',screen.getByRole('region',{name:'未排队任务'}))
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/queue/tasks/dequeue',expect.objectContaining({body:JSON.stringify({revision:7,task_ids:['A']})})))
 expect(await within(screen.getByRole('region',{name:'未排队任务'})).findByRole('button',{name:'查看任务摘要 任务 A'})).toBeVisible()
 expect(screen.queryByRole('region',{name:/并行组/})).not.toBeInTheDocument();expect(layoutCalls(fetcher)).toHaveLength(0)
})
it('returns an entire group to the shelf including the last queued tasks',async()=>{
 const waiting=[entry('A','a'),entry('C','c')].map(task=>({...task,status:'queued',scheduling:{plan_id:'old',mode:'parallel',stage:1}}))
 const {fetcher}=setup({...initial,waiting,available:[]});const handle=await screen.findByRole('button',{name:'拖动整个并行组 1'}),target=screen.getByRole('region',{name:'未排队任务'}),dataTransfer={setData:vi.fn(),effectAllowed:'move'}
 fireEvent.dragStart(handle,{dataTransfer});fireEvent.dragOver(target,{dataTransfer});fireEvent.drop(target,{dataTransfer})
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/queue/tasks/dequeue',expect.objectContaining({body:JSON.stringify({revision:7,task_ids:['A','C']})})))
 expect(await screen.findByText('把任务拖到这里排队')).toBeVisible();expect(within(target).getAllByRole('button',{name:/查看任务摘要/})).toHaveLength(2)
})
it('prioritizes returning to the shelf over merging onto its existing cards',async()=>{
 const a={...entry('A','same-device'),status:'queued'}
 const {fetcher,container}=setup({...initial,waiting:[a],available:[entry('B','same-device')]});await screen.findByRole('button',{name:'查看任务摘要 任务 B'})
 dragDrop(container,'A',container.querySelector('[data-queue-target="B"]')!)
 await waitFor(()=>expect(fetcher.mock.calls.some(([path])=>path==='/api/queue/tasks/dequeue')).toBe(true));expect(layoutCalls(fetcher)).toHaveLength(0);expect(screen.queryByRole('alert')).not.toBeInTheDocument()
})
it('supports touch return and preserves the committed queue after stale dequeue rejection',async()=>{
 const {fetcher,container}=setup({...initial,waiting:[{...entry('A','a'),status:'queued'}],available:[entry('C','c')]},true)
 const handle=await screen.findByRole('button',{name:'拖动 任务 A'}),target=screen.getByRole('region',{name:'未排队任务'}),previous=document.elementFromPoint
 Object.defineProperty(document,'elementFromPoint',{configurable:true,value:()=>target})
 try{
  fireEvent.pointerDown(handle,{pointerType:'touch',pointerId:9});fireEvent.pointerMove(handle,{pointerType:'touch',pointerId:9});fireEvent.pointerUp(handle,{pointerType:'touch',pointerId:9})
  expect(await screen.findByRole('alert')).toHaveTextContent('队列已变化');expect(fetcher.mock.calls.some(([path])=>path==='/api/queue/tasks/dequeue')).toBe(true)
  expect(container.querySelector('.queue-pending [data-queue-target="A"]')).not.toBeNull()
 }finally{Object.defineProperty(document,'elementFromPoint',{configurable:true,value:previous})}
})
