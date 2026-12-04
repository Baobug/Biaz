import {act,fireEvent,render,screen,waitFor,within} from '@testing-library/react'
import {expect,it,vi} from 'vitest'
import App from './App'
import {emptyState,type State,type Task} from './types'

const project={id:'project',name:'项目',description:'',scope:[],created_at:'2026-10-23T00:00:00Z'}
const task=(id:string):Task=>({id,project_id:project.id,name:`任务 ${id}`,module:'backend',entry:'https://synthetic.test',goal:'只读',status:'draft',mode:'simulation',graph_version:1,nodes:[],events:[],evidence:[],findings:[],messages:[],report:'',created_at:project.created_at,updated_at:project.created_at})
const tasks=[task('a'),task('b')]
function mockScopedState(){
 const fetcher=vi.fn(async(path:string)=>{const url=new URL(path,location.origin),id=url.searchParams.get('task_id');const state:State={...emptyState,projects:[project],tasks:id?tasks.filter(task=>task.id===id):tasks,task_catalog:tasks};return {ok:true,json:async()=>url.pathname==='/api/projects'?{projects:[project]}:state} as Response});vi.stubGlobal('fetch',fetcher);return fetcher
}

it('returns from task b to both tasks instead of retaining its detail filter',async()=>{
 history.replaceState(null,'','/?project=project&task=b#tasks/b');const fetcher=mockScopedState();render(<App/>);
 await screen.findByRole('heading',{name:'任务 b'})
 fireEvent.click(screen.getByRole('button',{name:'全部任务'}))
 await act(async()=>{window.dispatchEvent(new HashChangeEvent('hashchange'))})
 await screen.findByRole('heading',{name:'任务工作台'})
 await waitFor(()=>expect(screen.getByRole('button',{name:/^任务 a/})).toBeInTheDocument())
 expect(screen.getByRole('button',{name:/^任务 b/})).toBeInTheDocument()
 expect(new URL(location.href).searchParams.has('task')).toBe(false)
 expect(fetcher.mock.calls.some(([path])=>path==='/api/state?project_id=project')).toBe(true)
})

it('clears a material filter when the sidebar opens the project task list',async()=>{
 history.replaceState(null,'','/?project=project&task=b#intelligence');mockScopedState();render(<App/>);
 await screen.findByRole('combobox',{name:'当前任务'})
 fireEvent.click(within(screen.getByRole('navigation',{name:'主导航'})).getByRole('link',{name:'任务工作台'}))
 await act(async()=>{location.hash='#tasks';window.dispatchEvent(new HashChangeEvent('hashchange'))})
 await screen.findByRole('heading',{name:'任务工作台'})
 await waitFor(()=>expect(screen.getByRole('button',{name:/^任务 a/})).toBeInTheDocument())
 expect(screen.getByRole('combobox',{name:'当前任务'})).toHaveValue('')
})
