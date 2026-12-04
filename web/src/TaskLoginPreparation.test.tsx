import {render,screen,fireEvent} from '@testing-library/react'
import {describe,it,expect,vi} from 'vitest'
import TaskLoginPreparation from './TaskLoginPreparation'
import type {Task} from './types'
const task={id:'own-task',project_id:'own-project',mode:'native',status:'draft',login_preparation:{mode:'install',status:'awaiting_login',session_state:'not_provided',credential_ids:[]}} as unknown as Task
describe('task login preparation',()=>{
 it('requires human confirmation instead of equating opened app with logged in',()=>{const mutate=vi.fn().mockResolvedValue(undefined);render(<TaskLoginPreparation task={task} busy={false} onMutate={mutate}/>);expect(screen.getByText('等待你在设备上登录')).toBeInTheDocument();fireEvent.click(screen.getByRole('button',{name:'我已登录，保存登录准备'}));expect(mutate).toHaveBeenCalledWith('/api/tasks/own-task/login/confirm',{},expect.any(String))})
 it('can cancel preparation and explicitly inform the agent of absent provided login',()=>{const mutate=vi.fn().mockResolvedValue(undefined);render(<TaskLoginPreparation task={task} busy={false} onMutate={mutate}/>);fireEvent.click(screen.getByRole('button',{name:'取消登录准备'}));expect(mutate).toHaveBeenCalledWith('/api/tasks/own-task/login',{mode:'skip'},expect.any(String))})
 it('shows encrypted references without a secret value',()=>{render(<TaskLoginPreparation task={{...task,status:'running',login_preparation:{...task.login_preparation!,status:'ready',session_state:'user_confirmed',credential_ids:['intel-one']}}} busy={false} onMutate={vi.fn()}/>);expect(screen.getByText('已保存 1 条加密会话观察，按情报 ID 提供给 AI。')).toBeInTheDocument();expect(screen.queryByRole('button',{name:'我已登录，保存登录准备'})).not.toBeInTheDocument()})
})

it('can prepare and confirm login again on a replacement device while paused',()=>{
 const mutate=vi.fn().mockResolvedValue(undefined)
 const {rerender}=render(<TaskLoginPreparation task={{...task,status:'paused',device_serial:'replacement',login_preparation:{mode:'install',status:'not_requested',session_state:'not_provided',credential_ids:[]}}} busy={false} onMutate={mutate}/>)
 fireEvent.click(screen.getByRole('button',{name:'安装并打开 App'}))
 expect(mutate).toHaveBeenCalledWith('/api/tasks/own-task/login/prepare',{},expect.any(String))
 rerender(<TaskLoginPreparation task={{...task,status:'paused',device_serial:'replacement'}} busy={false} onMutate={mutate}/>)
 fireEvent.click(screen.getByRole('button',{name:'我已登录，保存登录准备'}))
 expect(mutate).toHaveBeenCalledWith('/api/tasks/own-task/login/confirm',{},expect.any(String))
})
