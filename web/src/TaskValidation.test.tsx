import {fireEvent,render,screen,within} from '@testing-library/react'
import {describe,expect,it} from 'vitest'
import TaskValidation from './TaskValidation'
import {candidateGroup,conciseTaskTitle,validationPresentation,type ValidationCandidate} from './validationPresentation'
import type {Task} from './types'

const base:Task={id:'task',project_id:'project',name:'合成验证任务',module:'reverse',mode:'native',status:'completed',entry:'sample:fixture',goal:'核对真实影响',graph_version:1,nodes:[],events:[],evidence:[],findings:[],report:'',messages:[],created_at:'',updated_at:''}
const candidate=(status:string,title='实际验证项'):ValidationCandidate=>({finding_id:`candidate-${status}`,title,status,module:'validation',priority:1,severity:'info',evidence_ids:[]})
const achieved:Task={...base,validation:{status:'blocked',agent_ready:true,candidates:[candidate('reproduced','页面调用'),candidate('blocked','动态加载')]},goal_review:{status:'achieved',summary:'当前目标已满足',round:3,criteria:[],next_actions:[]}}
const reference=(ref:string)=><span key={ref}>{ref}</span>

describe('validation outcomes and restrictions',()=>{
 it('keeps an achieved goal separate from restricted routes without rewriting host state',()=>{
  const before=JSON.stringify(achieved);render(<TaskValidation task={achieved} reference={reference}/>)
  expect(screen.getByText('目标已达成 · 部分候选受限')).toBeInTheDocument()
  expect(screen.getByText('已复现')).toBeInTheDocument();expect(screen.getByText('验证受限')).toBeInTheDocument()
  expect(screen.queryByText('条件阻塞')).not.toBeInTheDocument();expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  expect(screen.queryByText(/已确认.*漏洞/)).not.toBeInTheDocument();expect(JSON.stringify(achieved)).toBe(before)
 })
 it('shows unmet acceptance requirements prominently instead of treating all blocked candidates as the goal',()=>{
  const task={...achieved,goal_review:{...achieved.goal_review!,status:'continue',criteria:[{requirement:'核对目标账号归属',status:'gap',detail:'缺少与正常账号的独立对照',evidence_ids:[]}]}}
  render(<TaskValidation task={task} reference={reference}/>)
  expect(screen.getByText('仍有验收缺口')).toBeInTheDocument();expect(screen.getByText('缺少与正常账号的独立对照')).toBeVisible()
  expect(screen.queryByText('目标已达成 · 部分候选受限')).not.toBeInTheDocument()
 })
 it('does not invent goal acceptance for historical blocked stages',()=>{
  const view=validationPresentation({...achieved,goal_review:undefined})
  expect(view.achieved).toBe(false);expect(view.label).toBe('部分候选受限')
  expect(validationPresentation({...base,validation:{status:'blocked',agent_ready:false,candidates:[]}}).description).toContain('专属验证角色尚未就绪')
 })
 it('keeps unknown and unverified results pending and does not describe them as successful verification',()=>{
  const task={...base,validation:{status:'completed',agent_ready:true,candidates:[candidate('unverified'),candidate('needs_evidence'),candidate('future-status')]}}
  const view=validationPresentation(task);expect(view.counts.pending).toBe(3);expect(view.label).toBe('仍有待完成项');expect(candidateGroup('unverified')).toBe('pending')
 })
 it('retains the no-candidate and human prerequisite cases',()=>{
  expect(validationPresentation({...base,validation:{status:'completed',agent_ready:true,candidates:[]}}).label).toBe('无需补充验证')
  expect(validationPresentation({...achieved,goal_review:{...achieved.goal_review!,status:'waiting_user'}}).label).toBe('等待人工条件')
 })
})

describe('concise titles with traceable originals',()=>{
 it('removes bookkeeping from headings while leaving complete source records expandable',()=>{
  const original='研究线索 · intel_d5950fe0afd779e6f402f155'
  const c={...candidate('blocked',original),source_kind:'intelligence' as const,source_id:'intel_d5950fe0afd779e6f402f155',detail:'缺少生产可接受的写入前提，保留后续验证条件'}
  const task={...base,validation:{status:'blocked',agent_ready:true,candidates:[c]}}
  const view=render(<TaskValidation task={task} reference={reference}/>)
  expect(screen.queryByText(/intel_d5950/)).not.toBeInTheDocument()
  const group=screen.getByText('验证受限').closest('details')!;expect(group).not.toHaveAttribute('open')
  fireEvent.click(screen.getByText('验证受限'));fireEvent.click(screen.getByText('验证受限记录 1'))
  expect(screen.getByText(c.detail)).toBeVisible();expect(screen.queryByText(/intel_d5950/)).not.toBeInTheDocument()
  fireEvent.click(screen.getByText('原始记录'));expect(screen.getByText(/intel_d5950/)).toBeInTheDocument()
  for(const heading of view.container.querySelectorAll('summary,strong,h2'))expect(heading.textContent).not.toContain('intel_d5950')
  expect(c.title).toBe(original)
 })
 it('keeps meaningful subjects and source names without injecting an exploit conclusion',()=>{
  expect(conciseTaskTitle('动态代码加载面盘点（插件、升级包）','记录')).toBe('动态代码加载面盘点')
  expect(conciseTaskTitle('**组合假设 · intel_d5950fe0afd779e6f402f155**','组合验证')).toBe('组合验证')
  expect(conciseTaskTitle('__proto__ 处理检查','记录')).toBe('__proto__ 处理检查')
  render(<TaskValidation task={{...base,validation:{status:'running',agent_ready:true,candidates:[candidate('not_reproduced','正常访问控制')]}}} reference={reference}/>)
  const region=within(screen.getByRole('region',{name:'动态验证结果'}));expect(region.getByText('正常访问控制')).toBeInTheDocument();expect(region.queryByText('已确认漏洞')).not.toBeInTheDocument()
 })
})

 it('shows confirmed impact while preserving incomplete coverage',()=>{
  const task:Task={...achieved,status:'needs_evidence',goal_review:{...achieved.goal_review!,status:'continue',criteria:[{requirement:'其他覆盖',status:'gap',detail:'仅补剩余检查',evidence_ids:[]}]},evidence:[{id:'proof',kind:'validation_attempt',title:'宿主证据',content:'合成证明',created_at:''}],findings:[{dynamic_validation:{status:'verified',detail:'宿主确认',evidence_ids:['proof']},id:'confirmed',module:'validation',title:'合成已确认影响',severity:'high',verdict:'verified_dynamic',description:'宿主确认',evidence_ids:['proof']}]}
  render(<TaskValidation task={task} reference={reference}/>)
  expect(screen.getByText('已确认 1 项 · 任务待完成')).toBeInTheDocument()
  expect(screen.getByText('仅补剩余检查')).toBeVisible()
  expect(validationPresentation(task).achieved).toBe(false)
 })
