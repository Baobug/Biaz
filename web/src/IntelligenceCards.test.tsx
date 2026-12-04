import {fireEvent,render,screen,waitFor,within} from '@testing-library/react'
import {describe,it,expect,vi} from 'vitest'
import IntelligencePage from './IntelligencePage'
import type {Intelligence,Project} from './types'

const project:Project={id:'card-project',name:'合成项目',description:'',scope:[],created_at:'2026-10-26T08:00:00Z'}
const base={project_id:project.id,task_id:'task',type:'note',value:'完整原始观察',source:'synthetic fixture',masked:false,scope_status:'unassessed',created_at:project.created_at}
const items:Intelligence[]=[
 {...base,id:'high',name:'高价值入口',type:'endpoint',value:'https://fixture.test/profile',details:{value_level:'high',purpose:'定位身份与对象边界'}},
 {...base,id:'medium',name:'中价值组件',type:'component',details:{value_level:'medium'}},
 {...base,id:'low',name:'低价值配置',type:'config',details:{value_level:'low'}},
 {...base,id:'unknown',name:'未评级凭证',type:'aksk',value:'synthetic-aksk-original',research:{kind:'weak_signal',truth:'unknown',source_severity:'critical'}},
 {...base,id:'none',name:'已排除线索',details:{value_level:'none'}},
]
const renderPage=(rows=items)=>render(<IntelligencePage items={rows} project={project} tasks={[]} onChanged={vi.fn(async()=>{})}/>)
describe('intelligence cards and importance',()=>{
 it('filters every importance without inferring ratings from credential type or severity',()=>{
  renderPage()
  const region=screen.getByRole('region',{name:'情报记录'})
  expect(within(region).getAllByRole('article').map(e=>e.getAttribute('aria-label'))).toEqual(items.map(i=>i.name))
  for(const [level,name] of [['high','高价值入口'],['medium','中价值组件'],['low','低价值配置'],['unknown','未评级凭证'],['none','已排除线索']]){
   fireEvent.change(screen.getByLabelText('情报重要性筛选'),{target:{value:level}})
   expect(within(region).getAllByRole('article')).toHaveLength(1)
   expect(within(region).getByRole('article',{name})).toBeInTheDocument()
  }
  fireEvent.change(screen.getByLabelText('情报重要性筛选'),{target:{value:'unknown'}})
  expect(screen.getByText('synthetic-aksk-original')).toBeInTheDocument()
 })
 it('combines importance with search, type, research purpose and reset',()=>{
  renderPage()
  fireEvent.change(screen.getByLabelText('情报重要性筛选'),{target:{value:'high'}})
  fireEvent.change(screen.getByLabelText('搜索情报'),{target:{value:'身份与对象'}})
  expect(screen.getByRole('heading',{name:'高价值入口'})).toBeInTheDocument()
  fireEvent.change(screen.getByLabelText('情报类型筛选'),{target:{value:'component'}})
  expect(screen.getByText('没有匹配的情报')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button',{name:'清除筛选'}))
  fireEvent.click(screen.getByRole('button',{name:'弱信号资产 1'}))
  expect(screen.getAllByRole('article')).toHaveLength(1)
  expect(screen.getByRole('heading',{name:'未评级凭证'})).toBeInTheDocument()
  expect(screen.getByLabelText('情报重要性筛选')).toHaveValue('all')
 })
 it('opens complete raw content in a reader and copies it unchanged',async()=>{
  const raw='AK synthetic raw\n'+ 'long-original-'.repeat(100)+'\nEND-original',copy=vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:copy}})
  renderPage([{...items[0],value:raw,details:{...items[0].details,evidence:'host-evidence-original',value_reason:'真实用途与来源'}}])
  const button=screen.getByRole('button',{name:'查看详情'});button.focus();fireEvent.click(button)
  const dialog=screen.getByRole('dialog')
  expect(within(dialog).getByText(raw.replace(/\n/g,' '))).toBeInTheDocument()
  fireEvent.click(within(dialog).getByRole('button',{name:'复制完整原文'}))
  await waitFor(()=>expect(copy).toHaveBeenCalledWith(raw))
  fireEvent.keyDown(document,{key:'Escape'})
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();expect(button).toHaveFocus()
 })
 it('saves an explicit importance using the existing assessment field',async()=>{
  const fetcher=vi.fn(async(_path:RequestInfo|URL,_init?:RequestInit)=>({ok:true,json:async()=>items[0]}));vi.stubGlobal('fetch',fetcher)
  renderPage([items[3]])
  fireEvent.click(screen.getByRole('button',{name:'编辑'}))
  const dialog=within(screen.getByRole('dialog'))
  fireEvent.change(dialog.getByLabelText('重要性'),{target:{value:'medium'}})
  expect(dialog.getByText('发现位置、作用与利用价值').closest('details')).not.toHaveAttribute('open')
  fireEvent.click(dialog.getByRole('button',{name:'保存情报'}))
  await waitFor(()=>expect(fetcher).toHaveBeenCalled())
  const payload=JSON.parse(fetcher.mock.calls[0][1]!.body as string)
  expect(payload.details.value_level).toBe('medium');expect(payload.value).toBe('synthetic-aksk-original');expect(payload.research.source_severity).toBe('critical')
 })
 it('paginates cards and returns to the first page after filtering',()=>{
  const many=Array.from({length:30},(_,i)=>({...base,id:`row-${i}`,name:`观察 ${i}`,details:{value_level:(i===29?'high':'low') as 'high'|'low'}}))
  renderPage(many)
  expect(screen.getAllByRole('article')).toHaveLength(24)
  fireEvent.click(screen.getByRole('button',{name:'下一页'}));expect(screen.getAllByRole('article')).toHaveLength(6)
  fireEvent.change(screen.getByLabelText('情报重要性筛选'),{target:{value:'high'}})
  expect(screen.getAllByRole('article')).toHaveLength(1);expect(screen.getByRole('heading',{name:'观察 29'})).toBeInTheDocument()
 })
})
