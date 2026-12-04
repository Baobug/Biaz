import {fireEvent,render,screen,within} from '@testing-library/react'
import {describe,it,expect} from 'vitest'
import TaskTimeline, {TimelineSummary} from './TaskTimeline'
import {groupTaskTimeline} from './timelineProjection'
import type {Activity} from './types'

const event=(id:string,kind:string,message:string,second:number):Activity=>({id,kind,message,task_id:'test-task',created_at:new Date(Date.UTC(2026,9,26,8,37,second)).toISOString()})
const stages=[event('lease','device_capture','设备采集 preparing；准备 preparing；阶段 device_lease；Frida preparing。',0),event('root','device_capture','设备采集 preparing；准备 preparing；阶段 root；Root root。',1),event('https','https','HTTPS 证书 device_managed；信任 verified；应用 awaiting_app；已解密 0 条。',2),event('hook','device_capture','设备采集 ready；准备 preparing；阶段 hook；Frida starting。',3),event('ready','device_capture','设备采集 ready；被动 Hook ready；准备 ready；阶段 ready；Frida ready。',4)]

describe('task timeline device summaries',()=>{
 it('counts actual dispatches across old and new records, not refreshes or pauses',()=>{
  const events=[event('one','scheduler','开始执行客户端方向，按任务编排与设备互斥调度。',0),...stages,{...event('two','scheduler','开始验证',7),dispatch_module:'validation'},event('stop','scheduler','任务已暂停',8)]
  const view=render(<TaskTimeline events={events}/>);view.rerender(<TaskTimeline events={[...events]}/>)
  expect(screen.queryByText(/已派发至第/)).toBeNull();expect(screen.getByText('第 1 轮 ·')).toBeVisible();expect(screen.getByText('第 2 轮 ·')).toBeVisible()
  view.rerender(<TaskTimeline events={events.slice(-2)} dispatchRound={21}/>);expect(screen.getByText('第 21 轮 ·')).toBeVisible()
  const summary=render(<TimelineSummary events={events.slice(-2)} dispatchRound={21}/>);expect(summary.container).toHaveTextContent('2 条原始事件 · 已派发至第 21 轮 · 设备状态已合并');expect(summary.container.querySelector('strong')).toHaveTextContent(/^21$/)
 })
 it('groups normal preparation updates and preserves every original event',()=>{
  const events=[event('plan','planner','开始规划',0),...stages,event('finding','finding','发现已登记',5)],before=JSON.stringify(events)
  const rows=groupTaskTimeline(events);expect(rows).toHaveLength(3);expect(rows[1].kind).toBe('device')
  const reconstructed=rows.flatMap(row=>row.kind==='event'?[row.event]:row.events)
  expect(reconstructed).toEqual(events);expect(JSON.stringify(events)).toBe(before)
  render(<TaskTimeline events={events}/>)
  const timeline=screen.getByRole('list',{name:'任务时间线事件'});expect(within(timeline).getAllByRole('listitem')).toHaveLength(3)
  const summary=screen.getByText('设备环境准备完成');expect(summary).toBeVisible()
  expect(screen.getByText('5 条状态')).toBeVisible();expect(screen.getByText(stages[0].message)).not.toBeVisible()
  fireEvent.click(summary)
  for(const item of stages)expect(screen.getByText(item.message)).toBeVisible()
  expect(screen.getByText('16:37:00')).toBeInTheDocument()
 })
 it('keeps an actionable fault visible without expanding raw state fields',()=>{
  const failure=event('failed','device_capture','设备采集 blocked；准备 blocked；阶段 debugger。synthetic Frida timeout',5)
  render(<TaskTimeline events={[...stages,failure]}/>)
  expect(screen.getByText('设备环境需要处理')).toBeVisible()
  expect(screen.getByText(/包含 1 条异常记录 · synthetic Frida timeout/)).toBeVisible()
 })
 it('does not merge separate runs or a preparation separated by real work',()=>{
  expect(groupTaskTimeline([...stages,event('next','device_capture',stages[0].message,6)])).toHaveLength(2)
  expect(groupTaskTimeline([...stages,event('work','agent_command','rg source',5),event('close','device_capture','设备采集 stopped；准备 stopped；恢复 restored。',6)])).toHaveLength(3)
 })
})
