import {act,render,screen} from '@testing-library/react'
import {describe,it,expect,vi} from 'vitest'
import TaskDeviceEnvironment from './TaskDeviceEnvironment'
import type {Task} from './types'

const task:Task={id:'own-task',project_id:'own-project',name:'合成任务',mode:'native',module:'backend',entry:'https://example.invalid',goal:'合成准备检查',graph_version:1,nodes:[],events:[],evidence:[],findings:[],report:'',messages:[],created_at:'2026-10-26T04:07:05Z',updated_at:'2026-10-26T04:07:05Z',status:'draft',device_serial:'test-device',login_preparation:{mode:'install',status:'awaiting_login',session_state:'not_provided',credential_ids:[]},device_capture:{purpose:'login',preparation:'ready',status:'ready',ui:'ready',hook:'not_requested',debugger:'not_requested',cleanup:'pending',packets:3,dropped:0}}

describe('device preparation progress',()=>{
 it('separates an attach failure from an unconfirmed service and ready capture',()=>{
  render(<TaskDeviceEnvironment task={{...task,status:'running',device_capture:{...task.device_capture!,purpose:'testing',preparation:'degraded',preparation_ended_at:task.updated_at,hook:'blocked',hook_error:'Failed to attach: process not found',debugger:'starting'}}}/>)
  expect(screen.getByText('未附加：未找到目标进程')).toBeInTheDocument()
  expect(screen.getByText('就绪状态未确认')).toBeInTheDocument()
  expect(screen.queryByText('连接中')).not.toBeInTheDocument()
 })
 it('distinguishes an unrequested login capability from a testing coverage gap',()=>{
  render(<TaskDeviceEnvironment task={task}/>)
  expect(screen.getByText(/Frida 和被动 Hook 在正式测试时自动准备/)).toBeInTheDocument()
  expect(screen.getAllByText('登录阶段未请求')).toHaveLength(2)
  expect(screen.queryByText('已准备，存在覆盖缺口')).not.toBeInTheDocument()
  expect(screen.queryByRole('button',{name:'恢复任务环境'})).not.toBeInTheDocument()
 })
 it('shows which preparation phase is slow and keeps a live elapsed clock',()=>{
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-10-26T04:08:00Z'))
  const {unmount}=render(<TaskDeviceEnvironment task={{...task,device_capture:{...task.device_capture!,purpose:'testing',preparation:'preparing',preparation_stage:'debugger_resource',preparation_started_at:'2026-10-26T04:07:05Z'}}}/>)
  expect(screen.getByRole('status')).toHaveTextContent('准备 Frida 资源（首次可能需要下载） · 已等待 55 秒')
  act(()=>vi.advanceTimersByTime(2000))
  expect(screen.getByRole('status')).toHaveTextContent('已等待 57 秒')
  unmount()
  expect(vi.getTimerCount()).toBe(0)
 })
 it('keeps actual debugger failures and completed duration visible',()=>{
  render(<TaskDeviceEnvironment task={{...task,device_capture:{...task.device_capture!,purpose:'testing',preparation:'degraded',debugger:'blocked',debug_error:'官方资源请求失败：synthetic timeout',preparation_stage:'ready',preparation_started_at:'2026-10-26T04:07:05Z',preparation_ended_at:'2026-10-26T04:08:39Z'}}}/>)
  expect(screen.getByText('已准备，存在覆盖缺口')).toBeInTheDocument()
  expect(screen.getByRole('status')).toHaveTextContent('准备用时 94 秒')
  expect(screen.getByText(/synthetic timeout/)).toBeInTheDocument()
 })
})
