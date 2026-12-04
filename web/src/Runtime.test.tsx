import { useState } from 'react'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import RuntimeSettings, { TaskRuntimeFields, type ExecutionSelection, type RuntimeConfig } from './RuntimeSettings'
import ResourcePanel from './ResourcePanel'
import RuntimeRuns from './RuntimeRuns'
const json=(body:unknown)=>({ok:true,status:200,json:async()=>body}) as Response
const config:RuntimeConfig={providers:[{id:'provider',name:'合成 Provider',enabled:true,model:'test-model',base_url:'https://api.example.test/v1',credential_configured:true}],mcp:[],skills:[],agents:[]}
const dualConfig:RuntimeConfig={providers:config.providers,mcp:[],skills:[],agents:[{id:'server-lead',name:'服务端总览',builtin:true,enabled:true,role:'orchestrator',subagent_ids:['specialist']},{id:'client-lead',name:'客户端总览',builtin:true,enabled:true,role:'orchestrator',subagent_ids:['specialist']},{id:'specialist',name:'专家助手',enabled:true,role:'specialist'}]}
function SelectionHarness({module}:{module:'backend'|'reverse'|'both'}){
 const [selection,setSelection]=useState<ExecutionSelection>({provider_id:'',agent_id:'',network:false})
 return <><TaskRuntimeFields module={module} selection={selection} onSelection={setSelection}/><pre data-testid="selection">{JSON.stringify(selection)}</pre></>
}
describe('runtime configuration and capture controls',()=>{
 it('checks local versions without calling the installer',async()=>{
  const fetcher=vi.fn(async(path:string)=>json(path==='/api/runtime/config'?config:path==='/api/runtime/environment-check'?[{name:'adb',result:'35.0.2'}]:{}));vi.stubGlobal('fetch',fetcher)
  render(<RuntimeSettings/>);await screen.findByRole('button',{name:/合成 Provider/});fireEvent.click(screen.getByRole('button',{name:'一键检测环境'}));expect(await screen.findByText('adb：35.0.2')).toBeVisible();expect(fetcher.mock.calls.some(([path])=>path==='/api/runtime/defaults/detect')).toBe(false)
 })
 it('switches configuration tabs with arrow keys and keeps one tab in the focus order',async()=>{
  vi.stubGlobal('fetch',vi.fn(async(path:string)=>json(path==='/api/runtime/config'?config:path==='/api/runtime/status'?{available:true,version:'BaizAgent synthetic'}:{})))
  render(<RuntimeSettings/>);await screen.findByRole('button',{name:/合成 Provider/})
  const provider=screen.getByRole('tab',{name:/模型 Provider/}),mcp=screen.getByRole('tab',{name:/MCP 工具/}),agent=screen.getByRole('tab',{name:/Agent 角色/})
  fireEvent.keyDown(provider,{key:'ArrowRight'});expect(mcp).toHaveFocus();expect(mcp).toHaveAttribute('aria-selected','true');expect(provider).toHaveAttribute('tabindex','-1')
  fireEvent.keyDown(mcp,{key:'End'});expect(agent).toHaveFocus();expect(agent).toHaveAttribute('tabindex','0')
  fireEvent.keyDown(agent,{key:'ArrowRight'});expect(provider).toHaveFocus();expect(provider).toHaveAttribute('aria-selected','true')
  fireEvent.keyDown(provider,{key:'ArrowLeft'});expect(agent).toHaveFocus()
  fireEvent.keyDown(agent,{key:'Home'});expect(provider).toHaveFocus();expect(screen.getAllByRole('tab').filter(tab=>tab.tabIndex===0)).toHaveLength(1)
 })
 it('keeps existing credentials out of the editor and preserves them when saving',async()=>{
  const fetcher=vi.fn(async(path:string)=>json(path==='/api/runtime/config'?config:path==='/api/runtime/status'?{available:true,version:'codex synthetic'}:config.providers[0]));vi.stubGlobal('fetch',fetcher)
  render(<RuntimeSettings/>);fireEvent.click(await screen.findByRole('button',{name:/合成 Provider/}));expect(screen.getByLabelText('API Key')).toHaveValue('');fireEvent.change(screen.getByLabelText(/上下文窗口 tokens/),{target:{value:'272000'}});fireEvent.click(screen.getByRole('button',{name:'保存配置'}))
  await waitFor(()=>expect(fetcher.mock.calls.some(([p])=>p==='/api/runtime/config/providers/provider')).toBe(true));const call=fetcher.mock.calls.find(([p])=>p==='/api/runtime/config/providers/provider') as unknown as [string,RequestInit];expect(JSON.parse(String(call[1].body))).toMatchObject({token:'',clear_token:false,context_window:272000});expect(screen.queryByText('企业身份与项目权限')).not.toBeInTheDocument()
 })
 it('sends only registered device and explicit capture choices in the current context',async()=>{
  const fetcher=vi.fn(async(_path:string,init?:RequestInit)=>json(init?.method?{id:'capture',package:'com.example.app',serial:'emulator-test',status:'running',files:[],warnings:[],created_at:'2026-10-19T00:00:00Z'}:[]));vi.stubGlobal('fetch',fetcher)
  render(<ResourcePanel projectId="p" taskId="t" devices={[{serial:'emulator-test',model:'Synthetic',state:'online',platform:'android',android_version:'15',registered:true,emulator:true,root_status:'shell'}]}/>);
  fireEvent.change(screen.getByLabelText('已注册设备'),{target:{value:'emulator-test'}});fireEvent.change(screen.getByLabelText('Android 包名'),{target:{value:'com.example.app'}});fireEvent.click(screen.getByRole('button',{name:'开始采集'}));await screen.findByText('采集中')
  const call=fetcher.mock.calls.find(([path,init])=>path==='/api/resources'&&init?.method==='POST')!;expect(JSON.parse(String(call[1]?.body))).toEqual({project_id:'p',task_id:'t',serial:'emulator-test',package:'com.example.app',apks:true,logs:false});expect(fetcher.mock.calls.some(([p])=>p.includes('/root'))).toBe(false)
 })
 it('shows CLI readiness, builtin defaults, and autonomous capability selection',async()=>{
  const defaults={version:4,seeded_at:'2026-10-19T00:00:00Z',jadx_cli_ready:true,toolchain:{java_home:'/opt/jdk',uv:'/opt/uv',tools:[{id:'jadx',name:'jadx',available:true},{id:'sqlmap',name:'sqlmap',available:false}]},items:[{kind:'agents',id:'server-lead',name:'服务端总览',role:'orchestrator',subagent_ids:['web-api-recon','sql-injection'],installed:true,enabled:true,builtin:true,status:'installed'},{kind:'agents',id:'client-lead',name:'客户端总览',role:'orchestrator',subagent_ids:['mobile-reverse'],installed:true,enabled:true,builtin:true,status:'installed'},{kind:'agents',id:'web-api-recon',name:'Web API 侦察',role:'specialist',installed:true,enabled:true,builtin:true,status:'installed'},{kind:'agents',id:'sql-injection',name:'SQL 注入',role:'specialist',installed:true,enabled:true,builtin:true,status:'installed'},{kind:'agents',id:'mobile-reverse',name:'移动端逆向',role:'specialist',installed:true,enabled:true,builtin:true,status:'installed'},{kind:'skills',id:'android-reverse',name:'Android 逆向',installed:true,enabled:true,builtin:true,status:'installed'},{kind:'skills',id:'sqli-validation',name:'SQL 注入验证',installed:false,status:'missing'}],warnings:[]}
  const items:RuntimeConfig={providers:[],mcp:[{id:'jadx-mcp',name:'旧 JADX MCP',enabled:false,builtin:true,builtin_version:2,optional:true}],skills:[{id:'android-reverse',name:'Android 逆向',enabled:true,builtin:true,builtin_version:2,content:'x'}],agents:[{id:'mobile-reverse',name:'移动端逆向',enabled:true,builtin:true,builtin_version:2,content:'x',role:'specialist',mcp_ids:[],optional_mcp_ids:['jadx-mcp'],skill_ids:['android-reverse']}]}
  const detectResult={report:{version:4,jadx_cli_ready:true,seeded:['skills/sqli-validation'],existing:[],skipped:[]},status:{...defaults,items:defaults.items.map(item=>item.id==='sqli-validation'?{...item,installed:true,enabled:true,status:'installed'}:item)}}
  const fetcher=vi.fn(async(path:string,init?:RequestInit)=>json(path==='/api/runtime/config'?items:path==='/api/runtime/status'?{available:true,version:'codex synthetic'}:path==='/api/runtime/defaults/detect'&&init?.method==='POST'?detectResult:path==='/api/runtime/defaults'?defaults:{}));vi.stubGlobal('fetch',fetcher)
  render(<RuntimeSettings/>)
  await screen.findByText('内置默认项')
  expect(screen.getByText('版本 v4 · 6/7 已安装')).toBeInTheDocument()
  const roles=screen.getByRole('region',{name:'Agent 角色'}),skills=screen.getByRole('region',{name:'Skill 技能'}),mcp=screen.getByRole('region',{name:'MCP 工具'})
  expect(within(roles).getByText('服务端总览')).toBeInTheDocument()
  expect(within(roles).getAllByText('总览')).toHaveLength(2)
  expect(within(roles).getAllByText('AI 按需选择子 Agent、Skill 与 MCP')).toHaveLength(5)
  expect(within(roles).getByText('客户端总览')).toBeInTheDocument()
  expect(within(roles).getAllByText('专家')).toHaveLength(3)
  expect(within(skills).getByText('Android 逆向')).toBeInTheDocument()
  expect(within(skills).getByText('SQL 注入验证')).toBeInTheDocument()
  expect(within(skills).getByText('未安装')).toBeInTheDocument()
  expect(within(mcp).getByText('暂无默认项。')).toBeInTheDocument()
  expect(screen.getByText('JADX CLI 已就绪')).toBeInTheDocument()
  expect(screen.queryByText(/8650/)).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('tab',{name:/Agent 角色/}))
  fireEvent.click(await screen.findByRole('button',{name:/移动端逆向/}))
  expect(screen.getByText('内置 v2')).toBeInTheDocument()
  expect(screen.queryByRole('group',{name:'可选 MCP（缺失或停用时跳过）'})).not.toBeInTheDocument();expect(screen.getByText('AI 自主选择能力')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button',{name:'一键检测并安装'}))
  await waitFor(()=>expect(fetcher.mock.calls.some(([p,init])=>p==='/api/runtime/defaults/detect'&&init?.method==='POST')).toBe(true))
  expect(await screen.findByText('检测完成，已自动安装 1 个缺失默认项。')).toBeInTheDocument()
 })
 it('offers only ready providers and records the explicit executor selection',async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>json(config)));const onSelection=vi.fn();render(<TaskRuntimeFields module="backend" selection={{provider_id:'',agent_id:'',network:false}} onSelection={onSelection}/>);
  await screen.findByRole('option',{name:'合成 Provider · test-model'});fireEvent.change(screen.getByLabelText('模型 Provider'),{target:{value:'provider'}});expect(onSelection).toHaveBeenCalledWith(expect.objectContaining({provider_id:'provider',network:false}));expect(screen.queryByRole('button',{name:'模拟演示'})).not.toBeInTheDocument();expect(screen.getByRole('group',{name:'BaizAgent 执行'})).toBeInTheDocument();expect(screen.queryByLabelText(/最长执行时间/)).not.toBeInTheDocument();expect(onSelection.mock.calls[0][0]).not.toHaveProperty('timeout_seconds')
 })
 it('saves an unbound role and never resubmits legacy capability restrictions',async()=>{
  const legacy={id:'lead',name:'既有总览',enabled:true,role:'orchestrator',subagent_ids:['missing'],mcp_ids:['missing'],skill_ids:['missing'],optional_mcp_ids:['missing'],content:'负责路由'}
  const agents:RuntimeConfig={providers:[],mcp:[{id:'tool',name:'工具',enabled:true}],skills:[{id:'skill',name:'技能',enabled:true}],agents:[legacy,{id:'expert',name:'专家甲',enabled:true,role:'specialist'},{id:'disabled',name:'停用专家',enabled:false,role:'specialist'}]}
  const fetcher=vi.fn(async(path:string,init?:RequestInit)=>json(init?.method?{id:'team',name:'联合总览',enabled:true,role:'orchestrator',content:'负责路由'}:path==='/api/runtime/config'?agents:{}));vi.stubGlobal('fetch',fetcher)
  render(<RuntimeSettings/>);fireEvent.click(await screen.findByRole('tab',{name:/Agent 角色/}));fireEvent.click(await screen.findByRole('button',{name:/既有总览/}))
  expect(screen.getByText('当前可选：1 个子 Agent · 1 个 Skill · 1 个 MCP')).toBeInTheDocument()
  expect(screen.queryByRole('checkbox',{name:'专家甲'})).not.toBeInTheDocument()
  expect(screen.queryByRole('group',{name:'必需 MCP'})).not.toBeInTheDocument()
  expect(screen.queryByRole('group',{name:'可用 Skill'})).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button',{name:'保存配置'}))
  await waitFor(()=>expect(fetcher.mock.calls.some(([p,init])=>p==='/api/runtime/config/agents/lead'&&init?.method==='PUT')).toBe(true))
  const first=fetcher.mock.calls.find(([p])=>p==='/api/runtime/config/agents/lead')!
  const payload=JSON.parse(String(first[1]?.body));expect(payload).toMatchObject({role:'orchestrator',content:'负责路由'})
  for(const key of ['subagent_ids','skill_ids','mcp_ids','optional_mcp_ids'])expect(payload).not.toHaveProperty(key)
  fireEvent.click(screen.getByRole('button',{name:'新增'}))
  fireEvent.change(screen.getByLabelText('配置 ID'),{target:{value:'team'}});fireEvent.change(screen.getByLabelText('显示名称'),{target:{value:'联合总览'}});fireEvent.change(screen.getByLabelText('角色指令'),{target:{value:'负责路由'}});fireEvent.change(screen.getByRole('combobox',{name:'角色'}),{target:{value:'orchestrator'}})
  fireEvent.click(screen.getByRole('button',{name:'保存配置'}))
  await waitFor(()=>expect(fetcher.mock.calls.some(([p,init])=>p==='/api/runtime/config/agents/team'&&init?.method==='PUT')).toBe(true))
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
 })
 it('only offers custom roots and preserves choices across direction switches',async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>json(dualConfig)))
  const {rerender}=render(<SelectionHarness module="both"/>)
  await screen.findAllByRole('option',{name:'专家助手'})
  expect(screen.queryByRole('option',{name:'服务端总览'})).not.toBeInTheDocument()
  expect(screen.queryByRole('option',{name:'客户端总览'})).not.toBeInTheDocument()
  expect(screen.getByLabelText('服务端 Agent')).toHaveValue('')
  expect(screen.getByLabelText('客户端 Agent')).toHaveValue('')
  fireEvent.change(screen.getByLabelText('服务端 Agent'),{target:{value:'specialist'}})
  rerender(<SelectionHarness module="reverse"/>)
  expect(screen.getByLabelText('客户端 Agent')).toHaveValue('specialist')
  rerender(<SelectionHarness module="both"/>)
  expect(screen.getByLabelText('服务端 Agent')).toHaveValue('specialist')
  expect(screen.getByLabelText('客户端 Agent')).toHaveValue('')
 })
 it('shows a single custom server selector for backend modules',async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>json(dualConfig)))
  render(<SelectionHarness module="backend"/>)
  await screen.findByRole('option',{name:'专家助手'})
  expect(screen.getByLabelText('服务端 Agent')).toHaveValue('')
  expect(screen.queryByLabelText('客户端 Agent')).not.toBeInTheDocument()
 })
 it('hides all root selectors when only builtin or child-only agents exist',async()=>{
  const available={...dualConfig,agents:[...dualConfig.agents.filter(agent=>agent.id!=='specialist'),{id:'web-api-recon',name:'内置侦察',builtin:true,enabled:true,role:'specialist'},{id:'capability-research',name:'能力组合研究子 Agent',role:'specialist',enabled:true,subagent_only:true}]}
  vi.stubGlobal('fetch',vi.fn(async()=>json(available)))
  render(<SelectionHarness module="both"/>)
  await screen.findByRole('option',{name:'合成 Provider · test-model'})
  expect(screen.queryByLabelText('服务端 Agent')).not.toBeInTheDocument()
  expect(screen.queryByLabelText('客户端 Agent')).not.toBeInTheDocument()
  expect(screen.queryByRole('option',{name:'能力组合研究子 Agent'})).not.toBeInTheDocument()
  expect(screen.queryByRole('option',{name:'内置侦察'})).not.toBeInTheDocument()
  expect(screen.getByTestId('selection')).toHaveTextContent('"agent_id":""')
 })
 it('labels run history with the agent that executed each module',async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>json([{id:'run-server',module:'backend',status:'completed',agent_name:'服务端总览',thread_id:'thread-server',output:'完成',created_at:'2026-10-19T00:00:00Z',updated_at:'2026-10-19T00:00:00Z'},{id:'run-client',module:'reverse',status:'running',agent_name:'客户端总览',created_at:'2026-10-19T00:00:01Z',updated_at:'2026-10-19T00:00:01Z'}])))
  render(<RuntimeRuns projectId="p" taskId="t"/>)
  expect(await screen.findByText('服务端模块 · 服务端总览')).toBeInTheDocument()
  expect(screen.getByText('客户端模块 · 客户端总览')).toBeInTheDocument()
 })
 it('loads scoped isolated audit results and retains output beyond timeline limits',async()=>{
  const note='x'.repeat(1400)+'-audit-tail-preserved'
  const fetcher=vi.fn(async(path:string)=>json(path.startsWith('/api/runtime/guard-reviews')?[{id:'review',role:'guard-auditor',module:'backend',status:'completed',audit_entries:2,total_entries:5,truncated:true,created_at:'2026-10-20T00:00:00Z',result:{violations:[],notes:[note]}}]:[]))
  vi.stubGlobal('fetch',fetcher)
  render(<RuntimeRuns projectId="project-a" taskId="task-a"/>)
  expect(await screen.findByText('护栏审计子 Agent · 隔离只读')).toBeInTheDocument()
  fireEvent.click(screen.getByText('护栏审计子 Agent · 隔离只读'))
  fireEvent.click(screen.getByText('服务端 · 审计覆盖 2/5'))
  expect(screen.getByText(/审计建议仅用于风险控制/)).toBeInTheDocument()
  expect(document.querySelector('.history-audit-row pre')).toHaveTextContent('-audit-tail-preserved')
  expect(fetcher).toHaveBeenCalledWith('/api/runtime/guard-reviews?project_id=project-a&task_id=task-a',expect.anything())
 })
})
