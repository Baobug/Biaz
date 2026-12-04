import {fireEvent,render,screen,waitFor,within} from '@testing-library/react'
import {expect,it,vi} from 'vitest'
import TaskDeleteButton from './TaskDeleteButton'
import type {Task} from './types'
const task={id:'delete-fixture',name:'待删除任务',status:'completed',work_directory:'/workspace/project/task'} as Task
it('requires a concrete confirmation and deletes via API before notifying its parent',async()=>{
 const fetcher=vi.fn(async()=>({ok:true,json:async()=>({deleted:true,files_deleted:true})}));vi.stubGlobal('fetch',fetcher);const done=vi.fn()
 localStorage.setItem('baiz:route-view:delete-fixture','{}');render(<TaskDeleteButton task={task} onDeleted={done}/>);fireEvent.click(screen.getByRole('button',{name:'删除任务：待删除任务'}));expect(fetcher).not.toHaveBeenCalled();const dialog=screen.getByRole('dialog');expect(dialog).toHaveTextContent('/workspace/project/task');expect(dialog).toHaveTextContent('全局样本');fireEvent.click(within(dialog).getByRole('button',{name:'删除任务和本地文件'}));await waitFor(()=>expect(done).toHaveBeenCalledWith(task.id));expect(fetcher).toHaveBeenCalledWith('/api/tasks/delete-fixture',expect.objectContaining({method:'DELETE'}));expect(localStorage.getItem('baiz:route-view:delete-fixture')).toBeNull()
})
it('keeps the task visible on server refusal and disables deletion for active tasks',async()=>{
 vi.stubGlobal('fetch',vi.fn(async()=>({ok:false,status:409,json:async()=>({error:'任务执行进程尚未退出'})})));const done=vi.fn();const {rerender}=render(<TaskDeleteButton task={task} onDeleted={done}/>);fireEvent.click(screen.getByRole('button',{name:'删除任务：待删除任务'}));fireEvent.click(screen.getByRole('button',{name:'删除任务和本地文件'}));expect(await screen.findByRole('alert')).toHaveTextContent('尚未退出');expect(done).not.toHaveBeenCalled();fireEvent.click(screen.getByRole('button',{name:'取消'}));rerender(<TaskDeleteButton task={{...task,status:'running'}} onDeleted={done}/>);expect(screen.getByRole('button',{name:'删除任务：待删除任务'})).toBeDisabled()
})
