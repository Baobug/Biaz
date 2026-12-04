import {act,fireEvent,render,screen,waitFor,within} from '@testing-library/react'
import {it,expect,onTestFinished,vi} from 'vitest'
import App from './App'
import {emptyState,type Task} from './types'

it('puts the blackboard in task tabs and moves preparation and offline jobs below the main panel',async()=>{
 const viewport = Object.assign(new EventTarget(), {matches: false})
 vi.stubGlobal('matchMedia', () => viewport)
 onTestFinished(() => { vi.unstubAllGlobals() })
 const task:Task={id:'layout-task',project_id:'layout-project',name:'布局验收任务',module:'reverse',mode:'native',status:'completed',entry:'sample:fixture',goal:'合成布局检查',graph_version:1,nodes:[],events:[],evidence:[],findings:[],report:'',messages:[],created_at:'2026-10-26T08:00:00Z',updated_at:'2026-10-26T08:00:00Z',login_preparation:{mode:'install',status:'ready',session_state:'user_confirmed',credential_ids:[]}}
 const state={...emptyState,projects:[{id:'layout-project',name:'合成项目',description:'',scope:[],device_serial:'emulator-test',created_at:task.created_at}],tasks:[task]}
 const fetcher=vi.fn(async(input:RequestInfo|URL)=>{const path=String(input);let value:unknown=state
  if(path.endsWith('/reverse-jobs'))value={jobs:[{id:'offline-fixture',tool:'jadx',status:'completed',output_directory:'artifacts/fixture',log_file:'artifacts/fixture/log.txt'}]}
  if(path.endsWith('/blackboard'))value={entries:[{id:'entry',key:'observation/test',kind:'observation',title:'黑板独立内容',body:'shared fact',status:'open',version:1,run_id:'run',evidence_ids:[]}]}
  return {ok:true,json:async()=>value} as Response
 });vi.stubGlobal('fetch',fetcher);window.location.hash='#tasks/layout-task'
 render(<App/>);await screen.findByRole('heading',{name:'布局验收任务'})
 const tabs=screen.getByRole('tablist',{name:'任务内容'}),support=screen.getByRole('region',{name:'准备与辅助工具'})
 expect(tabs.compareDocumentPosition(support)&Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
 expect(within(support).getByRole('region',{name:'安装与人工登录'})).toBeInTheDocument()
 await screen.findByText(/1 项作业/)
 expect(within(screen.getByRole('region',{name:'本任务 AI Token 消耗'})).queryByRole('heading',{name:'离线工具作业'})).not.toBeInTheDocument()
 expect(screen.queryByRole('region',{name:'共享黑板'})).not.toBeInTheDocument()
 expect(fetcher.mock.calls.some(([path])=>String(path).endsWith('/blackboard'))).toBe(false)
 const graph=screen.getByRole('tab',{name:/^自主任务图/});fireEvent.keyDown(graph,{key:'ArrowRight'})
 await screen.findByText('黑板独立内容')
 const blackboard=screen.getByRole('tab',{name:'共享黑板'})
 expect(blackboard).toHaveFocus()
 expect(blackboard).toHaveAttribute('aria-selected','true')
 expect(within(screen.getByRole('tabpanel')).getByRole('region',{name:'共享黑板'})).toBeInTheDocument()
 expect(tabs).toHaveAttribute('aria-orientation','horizontal')
 act(() => { viewport.matches = true; viewport.dispatchEvent(new Event('change')) })
 expect(tabs).toHaveAttribute('aria-orientation','vertical')
 fireEvent.keyDown(blackboard,{key:'ArrowLeft'})
 expect(blackboard).toHaveFocus()
 fireEvent.keyDown(blackboard,{key:'ArrowUp'})
 expect(graph).toHaveFocus()
 expect(screen.getByRole('tabpanel')).toHaveAttribute('aria-labelledby',graph.id)
 await waitFor(()=>expect(screen.queryByRole('region',{name:'共享黑板'})).not.toBeInTheDocument())
})
