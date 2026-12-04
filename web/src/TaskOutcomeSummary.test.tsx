import {fireEvent,render,screen,within} from '@testing-library/react'
import {describe,it,expect,vi} from 'vitest'
import TaskOutcomeSummary from './TaskOutcomeSummary'
import {findingOutcomeText} from './taskOutcome'
import type {Task,Finding} from './types'

const finding:Finding={id:'confirmed',title:'Web 容器账号凭证外带',severity:'high',verdict:'verified_dynamic',description:'原始证据：synthetic-'+ 'x'.repeat(180),evidence_ids:['proof'],acceptance:'宿主验收提升；原始候选：candidate-record,candidate-prose；验收条目指纹 synthetic',analysis:{cause:'已有代码与动态记录',impact:'原始凭证 synthetic-'+ 'x'.repeat(180),remediation:'收紧来源校验'},dynamic_validation:{status:'verified',detail:'原始凭证 synthetic-'+ 'x'.repeat(180),evidence_ids:['proof']}}
const prose='复现（自有账号，实验室闭环）：第三方页面进入 TestWebActivity 后，通过上传桥方法把当前账号凭证发送至受控接收端；独立主机已核对凭证可用于该测试账号。'
const task:Task={id:'task',project_id:'project',name:'合成结果摘要',module:'reverse',mode:'native',status:'completed',entry:'sample:fixture',goal:'核对影响',graph_version:1,nodes:[],events:[],evidence:[{id:'proof',kind:'validation_attempt',title:'宿主确认',content:'合成动态记录',created_at:''}],findings:[finding],report:'',messages:[],created_at:'',updated_at:'',validation:{status:'completed',agent_ready:true,candidates:[{finding_id:'foreign',title:'其他入口',severity:'high',module:'validation',priority:10,status:'reproduced',detail:'不能把共享基线的其他入口写进当前漏洞摘要',evidence_ids:['proof']},{finding_id:'candidate-record',title:'执行记录',severity:'info',module:'validation',priority:2,status:'reproduced',detail:'reproduced（本轮 run runtime_run_fixture 独立复现）：\n1) 入口：原始投递与编号',evidence_ids:['proof']},{finding_id:'candidate-prose',title:'同链说明',severity:'info',module:'validation',priority:1,status:'reproduced',detail:prose+'\n1) 入口：原始逐步记录',evidence_ids:['proof']}]},goal_review:{status:'achieved',summary:'完整原始验收：包含其他排除项与运行过程',round:3,criteria:[{requirement:'账号影响',status:'met',detail:'完整影响记录',evidence_ids:['proof']}],next_actions:['后续建议与限制保留']}}

describe('concise achieved task outcome',()=>{
 it('summarizes confirmed entry, trigger and harm while retaining lab boundaries',()=>{
  render(<TaskOutcomeSummary task={task}/>)
  expect(screen.getByText('已确认 1 项漏洞')).toBeInTheDocument()
  expect(screen.getByRole('heading',{name:'Web 容器账号凭证外带'})).toBeInTheDocument()
  expect(screen.getByText(/自有账号，实验室闭环/)).toHaveTextContent('TestWebActivity')
  expect(screen.getByText(/自有账号，实验室闭环/)).toHaveTextContent('当前账号凭证发送至受控接收端')
  expect(screen.queryByText(/共享基线的其他入口/)).not.toBeInTheDocument()
  expect(screen.queryByText(/runtime_run_fixture/)).not.toBeInTheDocument()
  expect(screen.queryByText(/synthetic-xxx/)).not.toBeInTheDocument()
  expect(finding.description).toContain('x'.repeat(180))
 })
 it('keeps full acceptance and suggestions collapsed and links to findings',async()=>{
  const onView=vi.fn();render(<TaskOutcomeSummary task={task} onViewFindings={onView}/>)
  expect(screen.queryByText(task.goal_review!.summary)).not.toBeInTheDocument()
  fireEvent.click(screen.getByText('完整验收与后续建议'))
  expect(await screen.findByText(task.goal_review!.summary)).toBeInTheDocument()
  expect(screen.getByText('后续建议与限制保留')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button',{name:'查看发现详情'}));expect(onView).toHaveBeenCalledOnce()
 })
 it('does not promote candidates, missing proof, or simulated observations',()=>{
  const view=render(<TaskOutcomeSummary task={{...task,evidence:[],findings:[finding,{...finding,id:'pending',verdict:'unverified'}]}}/>)
  expect(screen.queryByText('已确认 1 项漏洞')).not.toBeInTheDocument()
  expect(screen.getByText('暂无已确认漏洞登记，完整验收结论见下方详情。')).toBeInTheDocument()
  view.rerender(<TaskOutcomeSummary task={{...task,mode:'simulation'}}/>)
  expect(screen.getByText('当前为模拟结果，不代表真实目标存在漏洞。')).toBeInTheDocument()
 })
 it('does not reuse candidate prose without an explicit promotion source',()=>{
  const legacy={...finding,acceptance:undefined,analysis:{...finding.analysis!,impact:'只读验证确认了测试对象的读取边界缺失'}}
  expect(findingOutcomeText(task,legacy)).toBe('只读验证确认了测试对象的读取边界缺失')
 })
 it('shows at most two confirmed findings ordered by severity',()=>{
  const onView=vi.fn(),rows=[{...finding,id:'low',title:'低危事实',severity:'low'},{...finding,id:'medium',title:'中危事实',severity:'medium'},finding]
  render(<TaskOutcomeSummary task={{...task,findings:rows}} onViewFindings={onView}/>)
  expect(screen.getByText('已确认 3 项漏洞')).toBeInTheDocument()
  const region=within(screen.getByRole('region',{name:'任务结果摘要'}))
  expect(region.getAllByRole('heading').map(h=>h.textContent)).toEqual(['Web 容器账号凭证外带','中危事实'])
  fireEvent.click(screen.getByRole('button',{name:'查看全部 3 项发现'}));expect(onView).toHaveBeenCalledOnce()
 })
 it('can expand an older review whose criteria and actions are null',async()=>{
  const legacy={...task,goal_review:{...task.goal_review,criteria:null,next_actions:null}} as unknown as Task
  render(<TaskOutcomeSummary task={legacy}/>)
  fireEvent.click(screen.getByText('完整验收与后续建议'))
  expect(await screen.findByText(task.goal_review!.summary)).toBeInTheDocument()
 })
})
