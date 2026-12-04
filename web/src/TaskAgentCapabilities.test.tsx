import {fireEvent,render,screen,waitFor} from '@testing-library/react'
import {afterEach,expect,it,vi} from 'vitest'
import TaskSideQuestions from './TaskSideQuestions'
import TaskModelCalls from './TaskModelCalls'
import TaskFindingRetests from './TaskFindingRetests'
import type {Task} from './types'
afterEach(()=>vi.unstubAllGlobals())
it('submits an independent question, displays saved partial output and offers cancellation',async()=>{
 const fetcher=vi.fn(async(input:RequestInfo|URL,init?:RequestInit)=>({ok:true,json:async()=>init?.method==='POST'?String(input).endsWith('/cancel')?{accepted:true}:{id:'question-one',question:'现在缺什么？',answer:'已记录的部分回答',status:'running',snapshot_at:'2026-10-27T02:00:00Z'}:[]}))
 vi.stubGlobal('fetch',fetcher);render(<TaskSideQuestions taskId="task-one"/>);fireEvent.change(screen.getByLabelText('追问内容'),{target:{value:'现在缺什么？'}});fireEvent.click(screen.getByRole('button',{name:'发送'}))
 expect(await screen.findByText('已记录的部分回答')).toBeInTheDocument();expect(screen.getByRole('button',{name:'停止回答'})).toBeEnabled();fireEvent.click(screen.getByRole('button',{name:'停止回答'}))
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/tasks/task-one/side-questions/question-one/cancel',expect.objectContaining({method:'POST'})))
 const sent=fetcher.mock.calls.find(([url,init])=>String(url)==='/api/tasks/task-one/side-questions'&&init?.method==='POST');expect(JSON.parse(sent?.[1]?.body as string)).toEqual(expect.objectContaining({question:'现在缺什么？',request_id:expect.any(String)}))
 expect(fetcher.mock.calls.some(([url])=>String(url).includes('/steer'))).toBe(false)
})
it('loads full model request details only when selected',async()=>{
 const call={id:'call-one',model:'test-model',operation:'turn',status:'failed',started_at:'2026-10-27T02:00:00Z',duration_ms:1500,first_token_ms:250,usage:{total_tokens:12},error:'连接中断'}
 const fetcher=vi.fn(async(input:RequestInfo|URL)=>({ok:true,json:async()=>String(input).endsWith('/call-one')?{...call,request:{key:'RAW-SYNTHETIC-KEY'},partial:'保存的部分输出'}:[call]}));vi.stubGlobal('fetch',fetcher);render(<TaskModelCalls taskId="task-one"/>);expect(await screen.findByText('test-model')).toBeInTheDocument();expect(fetcher).toHaveBeenCalledTimes(1)
 fireEvent.click(screen.getByRole('button',{name:'查看请求'}));expect(await screen.findByText('连接中断')).toBeInTheDocument();expect(screen.getByText(/RAW-SYNTHETIC-KEY/)).toBeInTheDocument();expect(screen.getByText(/保存的部分输出/)).toBeInTheDocument()
})
it('only offers retests for verified findings and links to the isolated task',async()=>{
 const task={id:'task-one',project_id:'project-one',findings:[{id:'verified',title:'已确认漏洞',verdict:'verified_dynamic',dynamic_validation:{status:'verified'}},{id:'candidate',title:'未验证候选',verdict:'unverified'}]} as Task
 const fetcher=vi.fn(async(_input:RequestInfo|URL,init?:RequestInit)=>({ok:true,json:async()=>init?.method==='POST'?{id:'job-one',finding_id:'verified',retest_task_id:'task-retest',status:'queued'}:[]}));vi.stubGlobal('fetch',fetcher);render(<TaskFindingRetests task={task}/>);expect(screen.getByText('已确认漏洞')).toBeInTheDocument();expect(screen.queryByText('未验证候选')).not.toBeInTheDocument();fireEvent.click(screen.getByRole('button',{name:'发起复测'}));expect(await screen.findByRole('link',{name:'打开复测任务'})).toHaveAttribute('href','/?project=project-one&task=task-retest#tasks/task-retest');expect(screen.getByRole('button',{name:'发起复测'})).toBeDisabled()
})
