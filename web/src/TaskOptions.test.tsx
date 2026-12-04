import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import App from './App'
import { defaultTaskGoals } from './taskGoals'
import { emptyState, type State, type Task } from './types'

const project = { device_serial:'emulator-5554', id: 'project-options', name: '方向与队列测试', description: '合成数据', scope: ['https://api.example.test'], created_at: '2026-10-19T00:00:00Z' }
const baseTask: Task = { id: 'options-task', project_id: project.id, name: '联合安全验证', module: 'both', entry: 'https://api.example.test', client_entry: 'sample:client-apk', goal: '分别完成两端动态验证', status: 'draft', mode: 'simulation', graph_version: 1, nodes: [], events: [], evidence: [], findings: [], report: '', messages: [], created_at: project.created_at, updated_at: project.created_at }
const runtimeConfig = { providers: [{ id: 'provider', name: '合成 Provider', enabled: true, model: 'test-model', base_url: 'https://api.example.test/v1', credential_configured: true }], mcp: [], skills: [], agents: [{ id: 'server-lead', name: '服务端总览', builtin: true, enabled: true, role: 'orchestrator', subagent_ids: ['web'] }, { id: 'client-lead', name: '客户端总览', builtin: true, enabled: true, role: 'orchestrator', subagent_ids: ['mobile'] }, { id: 'web', name: 'Web 专家', builtin: true, enabled: true, role: 'specialist' }] }
function mockAPI(tasks: Task[] = [], config = runtimeConfig) {
  const state: State = { ...emptyState, projects: [project], tasks, samples: [{ id: 'client-apk', name: 'synthetic.apk', platform: 'android', size: 10, sha256: 'synthetic', created_at: project.created_at }] }
  const fetchMock = vi.fn(async (path: string, init?: RequestInit) => {
    if(path==='/api/devices')return {ok:true,json:async()=>({devices:[{serial:'emulator-5554',registered:true,state:'online',model:'Pixel Demo'}]})} as Response
    if(path==='/api/overview')return {ok:true,json:async()=>({tasks:{total:tasks.length,queued:tasks.filter(t=>t.status==='queued').length,running:0,completed:0},findings:0,confirmed:0,dynamic_tested:0,pending:0,simulated:0,knowledge:0,severity:{},recent_tasks:tasks,recent_findings:[],activity:[]})} as Response
    if(path==='/api/runtime/config')return {ok:true,json:async()=>config} as Response
    if (path === '/api/tasks' && init?.method === 'POST') {
      const body=JSON.parse(String(init.body))
      const selection={...body.runtime,agent_id:body.runtime?.agent_id||(body.module==='reverse'?'client-lead':'server-lead')}
      const created = { ...baseTask, ...body, ...(body.mode==='native'?{runtime:{selection,provider:{name:'合成 Provider',model:'test-model'},agent:config.agents.find(agent=>agent.id===selection.agent_id)}}:{}) }
      state.tasks = [created]
      return { ok: true, json: async () => created } as Response
    }
    if (path.endsWith('/device') && init?.method==='POST') { const {serial}=JSON.parse(String(init.body));state.tasks=state.tasks.map(task=>({...task,device_serial:serial}));return {ok:true,json:async()=>state.tasks[0]} as Response }
    if (path.endsWith('/guard')) {
      const {enabled} = JSON.parse(String(init?.body))
      state.tasks = state.tasks.map(task => ({...task, runtime:task.runtime?{...task.runtime,selection:{...task.runtime.selection,guard_enabled:enabled}}:undefined,client_runtime:task.client_runtime?{...task.client_runtime,selection:{...task.client_runtime.selection,guard_enabled:enabled}}:undefined}))
      return {ok:true,json:async()=>state.tasks[0]} as Response
    }
    if (path.endsWith('/cancel')) {
      state.tasks = state.tasks.map(task => ({ ...task, status: 'cancelled', queue_position: 0 }))
      return { ok: true, json: async () => state.tasks[0] } as Response
    }
    return { ok: true, json: async () => state } as Response
  })
  vi.stubGlobal('fetch', fetchMock)
  return { fetchMock, state }
}
async function openCreate() {
  window.location.hash = '#tasks'
  render(<App/>)
  await screen.findByRole('heading', { name: '任务工作台' })
  fireEvent.click(screen.getByRole('button', { name: '创建任务' }))
  return within(screen.getByRole('dialog'))
}
async function pickSample(dialog: ReturnType<typeof within>) {
  fireEvent.click(dialog.getByRole('button', { name: '从样本库选择 APK' }))
  fireEvent.click(await dialog.findByRole('option', { name: /synthetic\.apk/ }))
}
async function fillTask(dialog: ReturnType<typeof within>, entry = 'https://api.example.test', goal: string | null = '保存动态验证证据') {
  const serverInput = dialog.queryByLabelText(/^服务端入口/)
  if (serverInput) fireEvent.change(serverInput, { target: { value: entry } })
  await dialog.findByRole('option', {name:'合成 Provider · test-model'})
  fireEvent.change(dialog.getByLabelText('模型 Provider'), {target:{value:'provider'}})
  fireEvent.change(dialog.getByLabelText('任务名称'), { target: { value: '新安全任务' } })
  await pickSample(dialog)
  if (goal !== null) fireEvent.change(dialog.getByLabelText('终点 / 验收目标'), { target: { value: goal } })
}
async function submitted(fetchMock: ReturnType<typeof vi.fn>) {
  await waitFor(() => expect(fetchMock.mock.calls.some(([path]) => path === '/api/tasks')).toBe(true))
  return JSON.parse(String(fetchMock.mock.calls.find(([path]) => path === '/api/tasks')![1].body))
}

describe('task directions and queue options', () => {
  it('renders discovery status and stop controls without login state', async () => {
    const task:Task={...baseTask,mode:'native',module:'backend',entry:'',api_discovery:{status:'observing',candidates:[{origin:'http://api.example.test',method:'GET',path:'/orders'}]}}
    const {fetchMock}=mockAPI([task])
    window.location.hash='#tasks/options-task'
    render(<App/>)
    expect(await screen.findByText('采集中')).toBeInTheDocument()
    expect(screen.getByText('GET /orders')).toBeInTheDocument()
    expect(screen.queryByRole('button',{name:'启动 BaizAgent 任务'})).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button',{name:'结束采集'}))
    await waitFor(()=>expect(fetchMock).toHaveBeenCalledWith('/api/tasks/options-task/discovery/stop',expect.objectContaining({method:'POST'})))
  })
  it('creates passive discovery with an APK and no provider or server URL',async()=>{
    const {fetchMock}=mockAPI();const dialog=await openCreate()
    expect(dialog.getByLabelText(/^服务端入口/)).not.toBeRequired()
    fireEvent.change(dialog.getByLabelText('任务名称'),{target:{value:'接口采集'}})
    await pickSample(dialog);fireEvent.click(dialog.getByRole('button',{name:'创建 BaizAgent 任务'}))
    expect(await submitted(fetchMock)).toMatchObject({module:'backend',entry:'',sample_id:'client-apk',runtime:{network:true}})
  })
  it('preserves a shared APK and the server URL across every direction switch',async()=>{
    const {fetchMock}=mockAPI()
    const dialog=await openCreate()
    await fillTask(dialog,'https://api.example.test/kept')
    fireEvent.click(dialog.getByRole('checkbox',{name:'客户端'}))
    expect(dialog.getByText('synthetic.apk')).toBeInTheDocument()
    expect(dialog.getByLabelText(/^服务端入口/)).toHaveValue('https://api.example.test/kept')
    fireEvent.click(dialog.getByRole('checkbox',{name:'服务端'}))
    expect(dialog.getByText('synthetic.apk')).toBeInTheDocument()
    expect(dialog.queryByLabelText(/^服务端入口/)).not.toBeInTheDocument()
    fireEvent.click(dialog.getByRole('checkbox',{name:'服务端'}))
    expect(dialog.getByLabelText(/^服务端入口/)).toHaveValue('https://api.example.test/kept')
    fireEvent.click(dialog.getByRole('checkbox',{name:'客户端'}))
    expect(dialog.getByText('synthetic.apk')).toBeInTheDocument()
    fireEvent.click(dialog.getByRole('button',{name:'创建 BaizAgent 任务'}))
    expect(await submitted(fetchMock)).toMatchObject({module:'backend',entry:'https://api.example.test/kept',sample_id:'client-apk'})
  })
  it('requires an execution device while leaving resource capture optional',async()=>{
    const {fetchMock,state}=mockAPI();state.projects=[{...project,device_serial:''}]
    const dialog=await openCreate();expect(dialog.getByLabelText('执行设备 / 模拟器')).toBeRequired()
    expect(dialog.getByRole('button',{name:'创建 BaizAgent 任务'})).toBeDisabled()
    await waitFor(()=>expect(dialog.getByLabelText('执行设备 / 模拟器')).toBeEnabled())
    fireEvent.change(dialog.getByLabelText('执行设备 / 模拟器'),{target:{value:'emulator-5554'}})
    fireEvent.click(dialog.getByRole('checkbox',{name:'客户端'}));await fillTask(dialog)
    expect(screen.getByText('资源采集')).toBeInTheDocument()
    fireEvent.click(dialog.getByRole('button',{name:'创建 BaizAgent 任务'}))
    expect(await submitted(fetchMock)).toMatchObject({device_serial:'emulator-5554'})
    expect(fetchMock.mock.calls.some(([path])=>path==='/api/resources'||path.endsWith('/packages'))).toBe(false)
  })
  it.each(['backend', 'reverse', 'both'] as const)('prefills and submits the %s acceptance goal without manual input', async module => {
    const { fetchMock } = mockAPI()
    const dialog = await openCreate()
    if (module !== 'backend') fireEvent.click(dialog.getByRole('checkbox', { name: '客户端' }))
    if (module === 'reverse') fireEvent.click(dialog.getByRole('checkbox', { name: '服务端' }))
    expect(dialog.getByLabelText('终点 / 验收目标')).toHaveValue(defaultTaskGoals[module])
    expect(dialog.getByRole('button', { name: '恢复默认目标' })).toBeDisabled()
    // Form character limits and the server's UTF-8 byte limit must both accept each full template.
    expect(defaultTaskGoals[module].length).toBeLessThanOrEqual(4000)
    expect(new TextEncoder().encode(defaultTaskGoals[module]).length).toBeLessThanOrEqual(8000)
    const entry = module === 'reverse' ? 'sample:client-apk' : 'https://api.example.test'
    await fillTask(dialog, entry, null)
    fireEvent.click(dialog.getByRole('button', { name: '创建 BaizAgent 任务' }))
    expect(await submitted(fetchMock)).toMatchObject({ module, goal: defaultTaskGoals[module], entry })
  })

  it('keeps independent direction drafts and restores only the current goal', async () => {
    mockAPI()
    const dialog = await openCreate()
    const goal = dialog.getByLabelText('终点 / 验收目标')
    fireEvent.change(goal, { target: { value: '服务端专项验收' } })
    fireEvent.click(dialog.getByRole('checkbox', { name: '客户端' }))
    expect(goal).toHaveValue(defaultTaskGoals.both)
    fireEvent.change(goal, { target: { value: '双方向专项验收' } })
    fireEvent.click(dialog.getByRole('checkbox', { name: '服务端' }))
    expect(goal).toHaveValue(defaultTaskGoals.reverse)
    fireEvent.change(goal, { target: { value: '客户端专项验收' } })
    fireEvent.click(dialog.getByRole('checkbox', { name: '客户端' }))
    expect(goal).toHaveValue('')
    expect(goal).toBeDisabled()
    expect(dialog.getByRole('button', { name: '恢复默认目标' })).toBeDisabled()
    fireEvent.click(dialog.getByRole('checkbox', { name: '客户端' }))
    expect(goal).toHaveValue('客户端专项验收')
    fireEvent.click(dialog.getByRole('button', { name: '恢复默认目标' }))
    expect(goal).toHaveValue(defaultTaskGoals.reverse)
    fireEvent.click(dialog.getByRole('checkbox', { name: '服务端' }))
    expect(goal).toHaveValue('双方向专项验收')
    fireEvent.click(dialog.getByRole('checkbox', { name: '客户端' }))
    expect(goal).toHaveValue('服务端专项验收')
    await fillTask(dialog, 'https://api.example.test', null)
    fireEvent.click(dialog.getByRole('button', { name: '取消' }))
    fireEvent.click(screen.getByRole('button', { name: '创建任务' }))
    expect(within(screen.getByRole('dialog')).getByLabelText('终点 / 验收目标')).toHaveValue(defaultTaskGoals.backend)
  })

  it('defaults to server only and sends explicit ordinary execution without a client entry', async () => {
    const { fetchMock } = mockAPI()
    const dialog = await openCreate()
    expect(dialog.getByRole('checkbox', { name: '服务端' })).toBeChecked()
    expect(dialog.getByRole('checkbox', { name: '客户端' })).not.toBeChecked()
    expect(dialog.queryByRole('checkbox', { name: /排队执行/ })).not.toBeInTheDocument()
    expect(dialog.queryByRole('button', {name:'模拟演示'})).not.toBeInTheDocument()
    expect(dialog.queryByRole('button', {name:'创建模拟任务'})).not.toBeInTheDocument()
    await fillTask(dialog)
    fireEvent.click(dialog.getByRole('button', { name: '创建 BaizAgent 任务' }))
    const body = await submitted(fetchMock)
    expect(body).toMatchObject({ module: 'backend', mode:'native', entry: 'https://api.example.test', sample_id: 'client-apk' })
    expect(body).not.toHaveProperty('client_entry')
  })

  it('allows client-only sample entry while omitting the combined client_entry field', async () => {
    const { fetchMock } = mockAPI()
    const dialog = await openCreate()
    fireEvent.click(dialog.getByRole('checkbox', { name: '客户端' }))
    fireEvent.click(dialog.getByRole('checkbox', { name: '服务端' }))
    await fillTask(dialog, 'sample:client-apk')
    fireEvent.click(dialog.getByRole('button', { name: '创建 BaizAgent 任务' }))
    const body = await submitted(fetchMock)
    expect(body).toMatchObject({ module: 'reverse', entry: 'sample:client-apk' })
    expect(body).not.toHaveProperty('client_entry')
  })

  it('submits both directions with the unified sample flowing to the client entry', async () => {
    const { fetchMock } = mockAPI()
    const dialog = await openCreate()
    fireEvent.click(dialog.getByRole('checkbox', { name: '客户端' }))
    await fillTask(dialog)
    fireEvent.click(dialog.getByRole('button', { name: '创建 BaizAgent 任务' }))
    const body = await submitted(fetchMock)
    expect(body).toMatchObject({ module: 'both', entry: 'https://api.example.test', client_entry: 'sample:client-apk' })
    expect(body).not.toHaveProperty('sample_id')
  })

  it('blocks submit without a test sample and accepts the task once one is picked', async () => {
    const { fetchMock } = mockAPI()
    const dialog = await openCreate()
    fireEvent.click(dialog.getByRole('checkbox', { name: '客户端' }))
    await dialog.findByRole('option', {name:'合成 Provider · test-model'})
    fireEvent.change(dialog.getByLabelText('模型 Provider'), {target:{value:'provider'}})
    fireEvent.change(dialog.getByLabelText('任务名称'), { target: { value: '新安全任务' } })
    fireEvent.change(dialog.getByLabelText(/^服务端入口/), { target: { value: 'https://api.example.test' } })
    fireEvent.change(dialog.getByLabelText('终点 / 验收目标'), { target: { value: '保存动态验证证据' } })
    fireEvent.click(dialog.getByRole('button', { name: '创建 BaizAgent 任务' }))
    expect(fetchMock.mock.calls.some(([path]) => path === '/api/tasks')).toBe(false)
    expect(dialog.getByRole('alert')).toHaveTextContent('请从样本库选择测试 APK 样本')
    await pickSample(dialog)
    fireEvent.click(dialog.getByRole('button', { name: '创建 BaizAgent 任务' }))
    expect(await submitted(fetchMock)).toMatchObject({ module: 'both', entry: 'https://api.example.test', client_entry: 'sample:client-apk' })
  })

  it('blocks an empty direction choice in both button state and submit handling', async () => {
    const { fetchMock } = mockAPI()
    const dialog = await openCreate()
    fireEvent.click(dialog.getByRole('checkbox', { name: '服务端' }))
    expect(dialog.getByRole('alert')).toHaveTextContent('请至少选择')
    expect(dialog.getByRole('button', { name: '创建 BaizAgent 任务' })).toBeDisabled()
    fireEvent.submit(screen.getByRole('dialog').querySelector('form')!)
    expect(fetchMock.mock.calls.some(([path]) => path === '/api/tasks')).toBe(false)
  })

  it('shows queue position and cancels a queued task from its detail without starting nodes', async () => {
    const queued = { ...baseTask, status: 'queued', queue_position: 2, nodes: [{ id: 'pending', title: '等待调度的侦察', kind: 'discovery', module: 'backend' as const, status: 'pending', depends_on: [], evidence_ids: [], summary: '' }] }
    const { fetchMock } = mockAPI([queued])
    window.location.hash = '#tasks/options-task'
    render(<App/>)
    await screen.findByRole('heading', { name: baseTask.name })
    expect(screen.getByText('排队中 · 队列 第 2 位')).toBeInTheDocument()
    expect(screen.getByText(/排队期间不执行节点/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '取消排队' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/tasks/options-task/cancel', expect.objectContaining({ method: 'POST', body: '{}' })))
    await screen.findByText('已取消')
    expect(fetchMock.mock.calls.some(([path]) => path.endsWith('/start'))).toBe(false)
  })

  it('shows queued position in the list and offers a separate cancellation action', async () => {
    const { fetchMock } = mockAPI([{ ...baseTask, status: 'queued', queue_position: 3 }])
    window.location.hash = '#tasks'
    render(<App/>)
    await screen.findByText(baseTask.name,{selector:'.task-row-body strong'})
    expect(screen.getByText('队列 第 3 位')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: `取消排队任务：${baseTask.name}` }))
    await waitFor(() => expect(fetchMock.mock.calls.some(([path]) => path.endsWith('/cancel'))).toBe(true))
  })

  it('includes combined tasks in both server and client filters', async () => {
    mockAPI([baseTask, { ...baseTask, id: 'backend-only', name: '仅服务端任务', module: 'backend' }, { ...baseTask, id: 'client-only', name: '仅客户端任务', module: 'reverse' }])
    window.location.hash = '#tasks'
    render(<App/>)
    await screen.findByText(baseTask.name,{selector:'.task-row-body strong'})
    fireEvent.click(screen.getByRole('button', { name: '服务端' }))
    expect(screen.getByText(baseTask.name,{selector:'.task-row-body strong'})).toBeInTheDocument()
    expect(screen.getByText('仅服务端任务',{selector:'.task-row-body strong'})).toBeInTheDocument()
    expect(screen.queryByText('仅客户端任务',{selector:'.task-row-body strong'})).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '客户端' }))
    expect(screen.getByText(baseTask.name,{selector:'.task-row-body strong'})).toBeInTheDocument()
    expect(screen.getByText('仅客户端任务',{selector:'.task-row-body strong'})).toBeInTheDocument()
    expect(screen.queryByText('仅服务端任务',{selector:'.task-row-body strong'})).not.toBeInTheDocument()
  })

  it('identifies both entry points, per-node module origin and the combined report', async () => {
    mockAPI([{ ...baseTask, status: 'completed', report: '# 合成联合报告', nodes: [{ id: 'server-dynamic', title: '服务端动态复核', module: 'backend', kind: 'dynamic', status: 'completed', depends_on: [], evidence_ids: [], summary: '模拟' }, { id: 'client-dynamic', title: '客户端动态复核', module: 'reverse', kind: 'dynamic', status: 'completed', depends_on: [], evidence_ids: [], summary: '模拟' }, { id: 'summary', title: '汇总报告', kind: 'report', status: 'completed', depends_on: ['server-dynamic', 'client-dynamic'], evidence_ids: [], summary: '模拟汇总' }] }])
    window.location.hash = '#tasks/options-task'
    render(<App/>)
    await screen.findByRole('heading', { name: baseTask.name })
    expect(screen.getByText('服务端入口')).toBeInTheDocument()
    expect(screen.getByText('客户端入口')).toBeInTheDocument()
    expect(screen.getByText('sample:client-apk')).toBeInTheDocument()
    expect(screen.getByText('服务端', { selector: '.module-origin' })).toBeInTheDocument()
    expect(screen.getByText('客户端', { selector: '.module-origin' })).toBeInTheDocument()
    expect(screen.getByText('两端汇总', { selector: '.module-origin' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('tab', { name: '报告' }))
    expect(screen.getByRole('heading', { name: '两端汇总报告' })).toBeInTheDocument()
    expect(screen.getByText(/汇总已确认漏洞、待确认观察和测试缺口/)).toBeInTheDocument()
  })

  it('shows the overview queue count while accepting legacy records without queue fields', async () => {
    mockAPI([{ ...baseTask, status: 'queued', queue_position: 1 }, { ...baseTask, id: 'legacy', module: 'backend', name: '旧任务', serial_queue: undefined, queue_position: undefined }])
    render(<App/>)
    await screen.findByRole('heading', { name: '工作总览' })
    expect(await screen.findByText(/排队中 1 项/)).toBeInTheDocument()
    expect(screen.getByRole('button',{name:/旧任务/})).toBeInTheDocument()
  })

  it('uses automatic direction agents without showing builtin choices', async () => {
    const { fetchMock } = mockAPI()
    const dialog = await openCreate()
    fireEvent.click(dialog.getByRole('checkbox', { name: '客户端' }))
    await dialog.findByRole('option', {name:'合成 Provider · test-model'})
    expect(dialog.queryByLabelText('服务端 Agent')).not.toBeInTheDocument()
    expect(dialog.queryByLabelText('客户端 Agent')).not.toBeInTheDocument()
    expect(dialog.queryByRole('option', {name:'服务端总览'})).not.toBeInTheDocument()
    fireEvent.change(dialog.getByLabelText('模型 Provider'), { target: { value: 'provider' } })
    await fillTask(dialog)
    fireEvent.click(dialog.getByRole('button', { name: '创建 BaizAgent 任务' }))
    expect((await submitted(fetchMock)).runtime).toMatchObject({ provider_id: 'provider', agent_id: '', guard_enabled:true })
  })

  it('submits a custom main agent while leaving the other direction automatic', async () => {
    const custom={id:'custom-audit',name:'专项自定义',builtin:false,enabled:true,role:'specialist',subagent_ids:[]}
    const {fetchMock}=mockAPI([],{...runtimeConfig,agents:[...runtimeConfig.agents,custom]})
    const dialog=await openCreate()
    fireEvent.click(dialog.getByRole('checkbox',{name:'客户端'}))
    await dialog.findAllByRole('option',{name:'专项自定义'})
    fireEvent.change(dialog.getByLabelText('服务端 Agent'),{target:{value:'custom-audit'}})
    expect(dialog.getByLabelText('客户端 Agent')).toHaveValue('')
    expect(dialog.queryByRole('option',{name:'Web 专家'})).not.toBeInTheDocument()
    await fillTask(dialog)
    fireEvent.click(dialog.getByRole('button',{name:'创建 BaizAgent 任务'}))
    expect((await submitted(fetchMock)).runtime).toMatchObject({agent_id:'custom-audit'})
  })

  it('can disable the task guard at creation without changing other runtime choices', async () => {
    const {fetchMock} = mockAPI()
    const dialog = await openCreate()
    fireEvent.change(dialog.getByLabelText(/^服务端入口/),{target:{value:'https://api.example.test'}})
    expect(dialog.getByRole('checkbox', {name:'启用任务护栏'})).toBeChecked()
    fireEvent.click(dialog.getByRole('checkbox', {name:'启用任务护栏'}))
    expect(dialog.getByText(/关闭风险复核/)).toBeInTheDocument()
    await dialog.findByRole('option', {name:'合成 Provider · test-model'})
    fireEvent.change(dialog.getByLabelText('模型 Provider'), {target:{value:'provider'}})
    await fillTask(dialog)
    fireEvent.click(dialog.getByRole('button', {name:'创建 BaizAgent 任务'}))
    expect((await submitted(fetchMock)).runtime).toMatchObject({provider_id:'provider',guard_enabled:false,network:false})
    expect((await submitted(fetchMock)).runtime).not.toHaveProperty('timeout_seconds')
    expect(dialog.queryByLabelText(/最长执行时间/)).not.toBeInTheDocument()
  })

  it('lets existing codex drafts change the guard before starting', async () => {
    const task:Task = {...baseTask,mode:'native',runtime:{provider:{name:'Provider',model:'model'},selection:{provider_id:'provider',agent_id:'server-lead',network:false,timeout_seconds:60}}}
    const {fetchMock} = mockAPI([task])
    window.location.hash = '#tasks/options-task'
    render(<App/>)
    const toggle = await screen.findByRole('checkbox', {name:'启用任务护栏'})
    expect(toggle).toBeChecked()
    fireEvent.click(toggle)
    expect(toggle).not.toBeChecked()
    await waitFor(()=>expect(fetchMock).toHaveBeenCalledWith('/api/tasks/options-task/guard',expect.objectContaining({method:'POST',body:'{"enabled":false}'})))
    await waitFor(()=>expect(screen.getByRole('checkbox', {name:'启用任务护栏'})).not.toBeChecked())
    expect(screen.getByRole('button',{name:'启动 BaizAgent 任务'})).toBeEnabled()
  })

  it('shows a fixed guard choice after queueing', async () => {
    const task:Task = {...baseTask,mode:'native',status:'queued',runtime:{provider:{name:'Provider',model:'model'},selection:{provider_id:'provider',agent_id:'server-lead',guard_enabled:false,network:false,timeout_seconds:60}}}
    mockAPI([task])
    window.location.hash = '#tasks/options-task'
    render(<App/>)
    expect(await screen.findByText('任务护栏已关闭')).toBeInTheDocument()
    expect(screen.queryByRole('checkbox',{name:'启用任务护栏'})).not.toBeInTheDocument()
    expect(screen.getByText(/关闭风险复核/)).toBeInTheDocument()
  })

  it('omits the client selector and clears client_agent_id for single-direction codex tasks', async () => {
    const { fetchMock } = mockAPI()
    const dialog = await openCreate()
    fireEvent.change(dialog.getByLabelText(/^服务端入口/),{target:{value:'https://api.example.test'}})
    await dialog.findByRole('option', {name:'合成 Provider · test-model'})
    expect(dialog.queryByLabelText('服务端 Agent')).not.toBeInTheDocument()
    expect(dialog.queryByLabelText('客户端 Agent')).not.toBeInTheDocument()
    fireEvent.change(dialog.getByLabelText('模型 Provider'), { target: { value: 'provider' } })
    await fillTask(dialog)
    fireEvent.click(dialog.getByRole('button', { name: '创建 BaizAgent 任务' }))
    expect((await submitted(fetchMock)).runtime).toMatchObject({ agent_id: '', client_agent_id: '' })
  })

  it('shows both direction agents, degraded warnings, and subagent activity', async () => {
    const codexTask: Task = { ...baseTask, mode: 'native', status: 'completed', runtime: { provider: { name: '合成 Provider', model: 'test-model' }, selection: { provider_id: 'provider', agent_id: 'server-lead', network: false, timeout_seconds: 60 }, agent: { id: 'server-lead', name: '服务端总览', role: 'orchestrator', subagent_ids: ['web', 'evidence'] }, warnings: ['服务端子 Agent 已停用'] }, client_runtime: { provider: { name: '合成 Provider', model: 'test-model' }, selection: { provider_id: 'provider', agent_id: 'client-lead', network: false, timeout_seconds: 60 }, agent: { id: 'client-lead', name: '客户端总览', role: 'orchestrator', subagent_ids: ['mobile'] }, warnings: ['客户端子 Agent 已停用'] }, events: [{ id: 'ev-sub', task_id: baseTask.id, kind: 'agent_subagent', message: 'specialist · 完成静态线索整理', created_at: project.created_at }, { id: 'ev-guard', task_id: baseTask.id, kind: 'guard', message: '护栏复核后拦截（delete_method/curl_request_flag）：使用 curl 指定 DELETE 方法', created_at: project.created_at }] }
    mockAPI([codexTask])
    window.location.hash = '#tasks/options-task'
    render(<App/>)
    await screen.findByRole('heading', { name: baseTask.name })
    const strip = document.querySelector('.runtime-agent-strip') as HTMLElement
    expect(within(strip).getByText('服务端总览')).toBeInTheDocument()
    expect(within(strip).getByText('总览 · 2 子 Agent')).toBeInTheDocument()
    expect(within(strip).getByText('客户端总览')).toBeInTheDocument()
    expect(within(strip).getByText('总览 · 1 子 Agent')).toBeInTheDocument()
    expect(screen.getByText('运行时配置降级')).toBeInTheDocument()
    expect(screen.getByText('服务端子 Agent 已停用')).toBeInTheDocument()
    expect(screen.getByText('客户端方向：客户端子 Agent 已停用')).toBeInTheDocument()
    expect(screen.getByText('specialist · 完成静态线索整理')).toBeInTheDocument()
    expect(document.querySelector('.event-marker.subagent')).not.toBeNull()
    expect(screen.getByText(/护栏复核后拦截/)).toBeInTheDocument()
    expect(document.querySelector('.event-marker.guard')).not.toBeNull()
  })
})

it('allows a retained paused task to choose a registered replacement device',async()=>{
 const task:Task={...baseTask,mode:'native',status:'paused',device_serial:'removed-device'}
 const {fetchMock}=mockAPI([task])
 window.location.hash='#tasks/options-task'
 render(<App/>)
 const picker=await screen.findByRole('combobox',{name:'执行设备 / 模拟器'})
 await screen.findByRole('option',{name:/Pixel Demo/})
 expect(picker).toBeEnabled()
 expect(screen.getByText('removed-device',{selector:'code'})).toBeInTheDocument()
 expect(screen.getByRole('button',{name:'确定'})).toBeDisabled()
 expect(screen.queryByRole('button',{name:'刷新可选设备'})).not.toBeInTheDocument()
 fireEvent.change(picker,{target:{value:'emulator-5554'}})
 expect(fetchMock.mock.calls.some(([path])=>path==='/api/tasks/options-task/device')).toBe(false)
 fireEvent.click(screen.getByRole('button',{name:'确定'}))
 await waitFor(()=>expect(fetchMock).toHaveBeenCalledWith('/api/tasks/options-task/device',expect.objectContaining({method:'POST',body:'{"serial":"emulator-5554"}'})))
 await waitFor(()=>expect(picker).toHaveValue('emulator-5554'))
})
