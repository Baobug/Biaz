import {fireEvent,render,screen,waitFor,within} from '@testing-library/react'
import {afterEach,expect,it,vi} from 'vitest'
import TaskGoalEditor from './TaskGoalEditor'
import {defaultTaskGoals} from './taskGoals'
import type {Task} from './types'

afterEach(()=>vi.unstubAllGlobals())
const task={id:'environment-fixture',name:'环境验收',status:'blocked',module:'reverse',goal:'必须非Root生产复验'} as Task
const hash='a'.repeat(64)

it('changes an old target only after an explicit save and sends its current fingerprint',async()=>{
 const fetcher=vi.fn(async(_path:string,init?:RequestInit)=>({ok:true,json:async()=>init?.method==='PUT'?{}:{goal:task.goal,goal_hash:hash}}))
 vi.stubGlobal('fetch',fetcher)
 render(<TaskGoalEditor task={task}/>);expect(fetcher).not.toHaveBeenCalled()
 fireEvent.click(screen.getByRole('button',{name:'调整验收目标'}))
 const field=await screen.findByDisplayValue(task.goal)
 expect(field).toHaveValue('必须非Root生产复验')
 fireEvent.click(screen.getByRole('button',{name:'恢复默认目标'}))
 expect(field).toHaveValue(defaultTaskGoals.reverse)
 expect(fetcher).toHaveBeenCalledTimes(1)
 fireEvent.click(screen.getByRole('button',{name:'保存目标'}))
 await waitFor(()=>expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
 expect(fetcher).toHaveBeenCalledTimes(2)
 const [path,options]=fetcher.mock.calls[1]
 expect(path).toBe('/api/tasks/environment-fixture/goal')
 expect(options?.method).toBe('PUT')
 expect(JSON.parse(String(options?.body))).toMatchObject({goal:defaultTaskGoals.reverse,expected_goal_hash:hash})
 expect(screen.getByRole('status')).toHaveTextContent('任务不会自动启动')
})

it('keeps the edit open on a stale fingerprint and never weakens a goal without saving',async()=>{
 const fetcher=vi.fn(async(_path:string,init?:RequestInit)=>init?.method==='PUT'?{ok:false,status:409,json:async()=>({error:'验收目标已变化，请重读当前目标后修改'})}:{ok:true,json:async()=>({goal:task.goal,goal_hash:hash})})
 vi.stubGlobal('fetch',fetcher);render(<TaskGoalEditor task={task}/>)
 fireEvent.click(screen.getByRole('button',{name:'调整验收目标'}));await screen.findByDisplayValue(task.goal)
 fireEvent.click(screen.getByRole('button',{name:'保存目标'}))
 expect(await screen.findByRole('alert')).toHaveTextContent('验收目标已变化')
 expect(within(screen.getByRole('dialog')).getByLabelText('终点 / 验收目标')).toHaveValue(task.goal)
})

it('requires an inactive task before editing',()=>{
 const fetcher=vi.fn();vi.stubGlobal('fetch',fetcher)
 const {rerender}=render(<TaskGoalEditor task={{...task,status:'running'}}/> )
 expect(screen.getByRole('button',{name:'调整验收目标'})).toBeDisabled()
 rerender(<TaskGoalEditor task={{...task,status:'queued'}}/>)
 expect(screen.getByRole('button',{name:'调整验收目标'})).toBeDisabled()
 expect(fetcher).not.toHaveBeenCalled()
})

it('makes production retesting optional in the default client and joint goals',()=>{
 for(const module of ['reverse','both'] as const){
  expect(defaultTaskGoals[module]).toContain('默认不额外要求非 Root 真机')
  expect(defaultTaskGoals[module]).toContain('只有用户在本任务目标中明确要求时')
  expect(defaultTaskGoals[module]).toContain('不得把直接读取私有文件')
  expect(defaultTaskGoals[module]).not.toContain('在无 root、无 adb、关闭 USB 调试的设备上')
 }
})
