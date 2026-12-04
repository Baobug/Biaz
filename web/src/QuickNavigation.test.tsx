import {fireEvent,render,screen,waitFor} from '@testing-library/react'
import {describe,expect,it,vi} from 'vitest'
import QuickNavigation from './QuickNavigation'
const pages=[{id:'overview',title:'工作总览',icon:'grid'},{id:'knowledge',title:'知识库',icon:'book'}]
const project={id:'project-test',name:'支付项目',description:'',scope:[],created_at:''}
describe('product quick navigation',()=>{
 it('searches destinations and opens the keyboard selected page',async()=>{
  const onPage=vi.fn(),onClose=vi.fn();render(<QuickNavigation pages={pages} projects={[project]} tasks={[]} onPage={onPage} onProject={vi.fn()} onTask={vi.fn()} onClose={onClose}/>);
  const input=screen.getByRole('combobox',{name:'搜索页面、项目或任务'});await waitFor(()=>expect(input).toHaveFocus());fireEvent.change(input,{target:{value:'知识'}});expect(screen.getAllByRole('option')).toHaveLength(1);fireEvent.keyDown(input,{key:'Enter'});expect(onPage).toHaveBeenCalledWith('knowledge');expect(onClose).toHaveBeenCalledOnce()
 })
 it('preserves project ownership when opening task results and closes with Escape',()=>{
  const onTask=vi.fn(),onClose=vi.fn();render(<QuickNavigation pages={pages} projects={[project]} tasks={[{id:'task-test',project_id:project.id,name:'接口审查',module:'backend',status:'draft'}]} onPage={vi.fn()} onProject={vi.fn()} onTask={onTask} onClose={onClose}/>);fireEvent.change(screen.getByRole('combobox'),{target:{value:'接口审查'}});fireEvent.click(screen.getByRole('option'));expect(onTask).toHaveBeenCalledWith(project.id,'task-test');fireEvent.keyDown(document,{key:'Escape'});expect(onClose).toHaveBeenCalledTimes(2)
 })
})
