import {fireEvent,render,screen,within,waitFor} from '@testing-library/react'
import {afterEach,expect,it,vi} from 'vitest'
import TaskExecutionDetails from './TaskExecutionDetails'
import TokenUsageSummary from './TokenUsageSummary'
import type {Task,Sample} from './types'
import {appDisplayName,testDirection} from './taskExecutionFacts'

afterEach(()=>vi.unstubAllGlobals())

const task={id:'summary',mode:'native',status:'running',module:'reverse',device_serial:'emulator-5554',work_directory:'/workspace/project/tasks/summary',runtime:{provider:{name:'智谱 GLM-1',model:'glm-5.3-flash'}},started_at:'2026-10-23T01:02:03Z',created_at:'2026-10-19T00:00:00Z'} as Task
const sample={id:'apk',name:'synthetic.apk',sha256:'a'.repeat(64)} as Sample

it('keeps execution inputs, model, directory and actual times inside the Token card',()=>{
 const view=render(<TokenUsageSummary><TaskExecutionDetails task={task} sampleId={sample.id} sample={sample}/></TokenUsageSummary>)
 const card=within(screen.getByRole('region',{name:'本任务 AI Token 消耗'}))
 for(const text of ['BaizAgent 执行','智谱 GLM-1 / glm-5.3-flash','synthetic.apk','emulator-5554','/workspace/project/tasks/summary'])expect(card.getByText(text)).toBeInTheDocument()
 expect(card.getByText(/09:02:03/)).toBeInTheDocument();expect(card.getByText('执行中')).toBeInTheDocument()
 view.rerender(<TokenUsageSummary><TaskExecutionDetails task={{...task,status:'completed',ended_at:'2026-10-23T02:04:05Z'}} sampleId={sample.id} sample={sample}/></TokenUsageSummary>)
 expect(card.getByText(/10:04:05/)).toBeInTheDocument();expect(card.getByText(/09:02:03/)).toBeInTheDocument()
})

it('does not use creation time for unknown history and keeps a draft device control available',()=>{
 const view=render(<TokenUsageSummary><TaskExecutionDetails task={{...task,status:'completed',started_at:undefined}}/></TokenUsageSummary>)
 expect(screen.queryByText(/2026/)).not.toBeInTheDocument();expect(screen.getAllByText('未记录').length).toBeGreaterThanOrEqual(2)
 view.rerender(<TokenUsageSummary><TaskExecutionDetails task={{...task,status:'draft',started_at:undefined}} deviceControl={<select aria-label="执行设备 / 模拟器"><option>测试设备</option></select>}/></TokenUsageSummary>)
 expect(within(screen.getByRole('region',{name:'本任务 AI Token 消耗'})).getByRole('combobox',{name:'执行设备 / 模拟器'})).toBeInTheDocument()
 expect(screen.getByText('尚未开始')).toBeInTheDocument()
})
it('shows validation gaps for historical completed tasks and pending goal rounds',()=>{
 const blocked={...task,status:'completed',validation:{status:'blocked',agent_ready:true,summary:'缺正常业务交互与回调证据',candidates:[]}}
 const view=render(<TaskExecutionDetails task={blocked}/>)
 expect(screen.getByText('执行结束，但验证存在阻塞')).toBeInTheDocument()
 expect(screen.getByText('缺正常业务交互与回调证据')).toBeInTheDocument()
 view.rerender(<TaskExecutionDetails task={{...blocked,status:'queued',goal_review:{status:'continue',summary:'本轮还需核对回调',round:2,criteria:[],next_actions:['复用静态材料补测只读JSAPI']}}}/>)
 expect(screen.getByText('验收目标尚未达成')).toBeInTheDocument()
 expect(screen.getByText('复用静态材料补测只读JSAPI')).toBeInTheDocument()
})
it('does not report validation blockage once the goal is achieved',async()=>{
 const blockedCandidate={finding_id:'candidate_b',source_kind:'blackboard' as const,title:'组合假设',module:'validation',severity:'info',priority:1,status:'blocked',detail:'研究路径断点',evidence_ids:[]}
 const achieved={...task,status:'completed',validation:{status:'blocked',agent_ready:true,summary:'仍有已登记的阻塞候选',candidates:[blockedCandidate]},goal_review:{status:'achieved',summary:'B类账号接管已闭环，其余为排除结论与已登记断点',round:3,criteria:[],next_actions:['生产口径复核接收端']}}
 render(<TaskExecutionDetails task={achieved}/>)
 expect(screen.getByText('验收目标已达成')).toBeInTheDocument()
 expect(screen.queryByText('执行结束，但验证存在阻塞')).not.toBeInTheDocument()
 expect(screen.queryByText('生产口径复核接收端')).not.toBeInTheDocument()
 fireEvent.click(screen.getByText('完整验收与后续建议'))
 expect(await screen.findByText('生产口径复核接收端')).toBeInTheDocument()
})

it('shows verified app identity, actual test direction and the associated project scope',()=>{
 const enriched={...task,project_id:'project',module:'both',sample_identities:[{sample_id:sample.id,sha256:sample.sha256,package:'com.fixture.app',app_name:'已核验应用',version_name:'8.3.1',version_code:'8031300'}]} as Task
 const project={id:'project',name:'项目',scope:['*.example.test','10.0.0.0/24'],description:'',created_at:''}
 render(<TaskExecutionDetails task={enriched} project={project} sampleId={sample.id} sample={sample}/>)
 for(const text of ['已核验应用','8.3.1','com.fixture.app','客户端 + 服务端','*.example.test','10.0.0.0/24'])expect(screen.getByText(text)).toBeInTheDocument()
 expect(screen.getByText(/8031300/)).toBeInTheDocument()
 expect(testDirection.backend).toBe('服务端');expect(testDirection.reverse).toBe('客户端')
})

it('opens only the task-bound directory and displays host failures',async()=>{
 const fetcher=vi.fn().mockResolvedValueOnce({ok:true,json:async()=>({opened:true})}).mockResolvedValueOnce({ok:false,status:503,json:async()=>({error:'合成打开失败'})})
 vi.stubGlobal('fetch',fetcher);render(<TaskExecutionDetails task={task} folderSupported/>)
 fireEvent.click(screen.getByRole('button',{name:'打开目录'}));expect(await screen.findByRole('status')).toHaveTextContent('已打开任务工作目录。')
 expect(fetcher).toHaveBeenCalledWith('/api/tasks/summary/directory/open',expect.objectContaining({method:'POST',body:'{}'}))
 fireEvent.click(screen.getByRole('button',{name:'打开目录'}));expect(await screen.findByRole('alert')).toHaveTextContent('合成打开失败')
})

it('uses only matching identity enrichment and does not poll name parsing with task status updates',async()=>{
 const identity={sample_id:sample.id,sha256:sample.sha256,package:'com.fixture.app',version_name:'1.2.3'}
 const current={...task,project_id:'project',sample_identities:[identity]}
 const fetcher=vi.fn().mockResolvedValue({ok:true,json:async()=>({apps:[{...identity,app_name:'静态识别应用',version_name:'错误覆盖版本'},{...identity,sample_id:'foreign-sample',app_name:'其他任务应用'}]})})
 vi.stubGlobal('fetch',fetcher);const view=render(<TaskExecutionDetails task={current} sample={sample} sampleId={sample.id} sampleInfoSupported/>)
 expect(await screen.findByText('静态识别应用')).toBeInTheDocument();expect(screen.getByText('1.2.3')).toBeInTheDocument();expect(screen.queryByText('错误覆盖版本')).not.toBeInTheDocument();expect(screen.queryByText('其他任务应用')).not.toBeInTheDocument()
 view.rerender(<TaskExecutionDetails task={{...current,status:'completed'}} sample={sample} sampleId={sample.id} sampleInfoSupported/>)
 await waitFor(()=>expect(fetcher).toHaveBeenCalledTimes(1))
 expect(appDisplayName(identity,{...sample,source:'upload',name:'假品牌_99.apk',version_name:'99'})).toBe('名称未识别')
})

it('keeps missing metadata honest and does not display another project authorization scope',()=>{
 render(<TaskExecutionDetails task={{...task,project_id:'project'}} project={{id:'other',name:'其他项目',scope:['foreign.example'],description:'',created_at:''}}/>)
 expect(screen.queryByText('foreign.example')).not.toBeInTheDocument();expect(screen.getByText('未配置域名 / IP 范围')).toBeInTheDocument();expect(screen.getByText('未指定 App')).toBeInTheDocument();expect(screen.getByRole('button',{name:'打开目录'})).toBeDisabled()
})

it('can show draft APK facts before execution and cancels its display request on unmount',async()=>{
 const app={sample_id:sample.id,sha256:sample.sha256,package:'com.fixture.draft',app_name:'草稿样本应用',version_name:'2.3.4'}
 const fetcher=vi.fn().mockResolvedValue({ok:true,json:async()=>({apps:[app]})});vi.stubGlobal('fetch',fetcher)
 const view=render(<TaskExecutionDetails task={{...task,status:'draft',started_at:undefined,sample_id:sample.id,sample_identities:undefined}} sample={sample} sampleId={sample.id} sampleInfoSupported/>)
 expect(await screen.findByText('草稿样本应用')).toBeInTheDocument();expect(screen.getByText('2.3.4')).toBeInTheDocument();expect(screen.getByText('尚未开始')).toBeInTheDocument()
 const signal=fetcher.mock.calls[0][1].signal as AbortSignal;view.unmount();expect(signal.aborted).toBe(true)
})

it('labels a blocked acceptance prerequisite separately from a failed reproduction',()=>{
 const blocked={...task,status:'blocked',validation:{status:'blocked',agent_ready:true,candidates:[]},goal_review:{status:'blocked',summary:'已复现链保留；等待明确要求的额外测试环境',round:1,criteria:[{requirement:'额外验收环境',status:'blocked',detail:'当前不可用',evidence_ids:[]}],next_actions:['提供对应设备后恢复']}} as Task
 render(<TaskExecutionDetails task={blocked}/>)
 expect(screen.getByText('验收条件待满足')).toBeInTheDocument()
 expect(screen.queryByText('执行结束，但验证存在阻塞')).not.toBeInTheDocument()
 expect(screen.getByRole('button',{name:'调整验收目标'})).toBeEnabled()
})

it('shows confirmed impact above remaining acceptance gaps without claiming task completion',()=>{
 const partial:Task={...task,status:'needs_evidence',evidence:[{id:'proof',kind:'validation_attempt',title:'宿主确认',content:'fixture',created_at:''}],findings:[{id:'confirmed',title:'合成已确认影响',severity:'high',verdict:'verified_dynamic',description:'fixture',evidence_ids:['proof'],dynamic_validation:{status:'verified',detail:'宿主核对',evidence_ids:['proof']}}],goal_review:{status:'continue',summary:'只补剩余功能检查',round:2,criteria:[{requirement:'剩余覆盖',status:'gap',detail:'条件尚未完成',evidence_ids:[]}],next_actions:['只补剩余检查']}}
 render(<TaskExecutionDetails task={partial}/>)
 expect(screen.getByText('已确认 1 项漏洞')).toBeVisible()
 expect(screen.getByText('剩余验收待完成')).toBeVisible()
 expect(screen.getByRole('region',{name:'验收目标与阻塞'})).toBeVisible()
 expect(screen.getByText('只补剩余功能检查')).toBeVisible()
 expect(screen.queryByText('验收目标已达成')).not.toBeInTheDocument()
})
