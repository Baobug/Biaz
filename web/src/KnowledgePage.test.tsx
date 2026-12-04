import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import KnowledgePage from './KnowledgePage'
import type { Knowledge } from './types'
const items:Knowledge[]=[{id:'k-a',project_id:'p',task_id:'task',title:'接口权限经验',category:'服务端',topic:'权限',content:'中文正文\n第二行',created_at:'2026-10-22T00:00:00Z'},{id:'k-b',project_id:'',task_id:'',title:'组件审计方法',category:'客户端',topic:'组件',content:'第二份正文',created_at:'2026-10-22T00:00:01Z'}]
const response=(body:unknown,status=200)=>({ok:status<400,status,json:async()=>body,blob:async()=>new Blob([JSON.stringify(body)])}) as Response
const props=()=>({items,onChanged:vi.fn(async()=>{}),onOpenSource:vi.fn(),hasSource:()=>true})
describe('global usable knowledge',()=>{
 it('removes publishing and exports only checked IDs using the selected format',async()=>{
  const fetch=vi.fn(async()=>response({items}));vi.stubGlobal('fetch',fetch);vi.stubGlobal('URL',Object.assign(URL,{createObjectURL:vi.fn(()=> 'blob:test'),revokeObjectURL:vi.fn()}));vi.spyOn(HTMLAnchorElement.prototype,'click').mockImplementation(()=>{})
  render(<KnowledgePage {...props()}/>);expect(screen.queryByText('待发布')).not.toBeInTheDocument();expect(screen.queryByText('已发布')).not.toBeInTheDocument();expect(screen.getByRole('button',{name:'导出所选'})).toBeDisabled()
  fireEvent.click(screen.getByLabelText('选择 接口权限经验'));fireEvent.change(screen.getByLabelText('知识导出格式'),{target:{value:'zip'}});fireEvent.click(screen.getByRole('button',{name:'导出所选'}))
  await waitFor(()=>expect(fetch).toHaveBeenCalledWith('/api/knowledge/export',expect.objectContaining({method:'POST',body:'{"ids":["k-a"],"format":"zip"}'})))
  expect(await screen.findByText('已导出 1 条知识')).toBeInTheDocument()
 })
 it('supports multiple input files and lets the user choose individual entries before import',async()=>{
  const changed=vi.fn(async()=>{}),fetch=vi.fn(async(path:string)=>response(path.endsWith('/preview')?{items,sources:['a.csv','b.json'],total:2}:{imported:1,skipped:0}));vi.stubGlobal('fetch',fetch)
  render(<KnowledgePage {...props()} onChanged={changed}/>);
  fireEvent.change(screen.getByLabelText('导入知识文件'),{target:{files:[new File(['a'],'a.csv'),new File(['b'],'b.json')]}})
  const dialog=await screen.findByRole('dialog');expect(fetch.mock.calls[0][0]).toBe('/api/knowledge/import/preview')
  fireEvent.click(within(dialog).getByLabelText('导入 组件审计方法'));fireEvent.click(within(dialog).getByRole('button',{name:'导入所选 1 条'}))
  await waitFor(()=>expect(fetch).toHaveBeenCalledWith('/api/knowledge/import',expect.objectContaining({method:'POST',body:JSON.stringify({items:[items[0]]})})))
  expect(await screen.findByText('已导入 1 条知识，跳过 0 条重复内容')).toBeInTheDocument();expect(changed).toHaveBeenCalledOnce();expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
 })
 it('selects current search results and requires a concrete confirmation before bulk deletion',async()=>{
  const changed=vi.fn(async()=>{}),fetch=vi.fn(async()=>response({deleted:1}));vi.stubGlobal('fetch',fetch)
  render(<KnowledgePage {...props()} onChanged={changed}/>);fireEvent.change(screen.getByLabelText('搜索知识'),{target:{value:'权限'}});fireEvent.click(screen.getByLabelText('全选当前结果'))
  expect(screen.getByText('已选 1 条')).toBeInTheDocument();fireEvent.click(screen.getByRole('button',{name:'删除所选'}));expect(fetch).not.toHaveBeenCalled();let dialog=screen.getByRole('dialog');expect(within(dialog).getByText('接口权限经验')).toBeInTheDocument()
  fireEvent.click(within(dialog).getByRole('button',{name:'取消'}));expect(fetch).not.toHaveBeenCalled();fireEvent.click(screen.getByRole('button',{name:'删除所选'}));dialog=screen.getByRole('dialog');fireEvent.click(within(dialog).getByRole('button',{name:'确认删除知识'}))
  await waitFor(()=>expect(fetch).toHaveBeenCalledWith('/api/knowledge/delete',expect.objectContaining({method:'POST',body:'{"ids":["k-a"]}'})));expect(changed).toHaveBeenCalledOnce()
 })
 it('keeps import selection available when persistence fails',async()=>{
  vi.stubGlobal('fetch',vi.fn(async(path:string)=>path.endsWith('/preview')?response({items,sources:['a.json','a.json'],total:2}):response({error:'本地入库失败'},400)))
  render(<KnowledgePage {...props()}/>);fireEvent.change(screen.getByLabelText('导入知识文件'),{target:{files:[new File(['[]'],'a.json')]}})
  const dialog=await screen.findByRole('dialog');fireEvent.click(within(dialog).getByRole('button',{name:'导入所选 2 条'}));expect(await within(dialog).findByText('本地入库失败')).toBeInTheDocument();expect(within(dialog).getByLabelText('导入 接口权限经验')).toBeChecked()
 })
})

it('reads the full entry in a dialog and restores focus without losing batch selection',async()=>{
 const content='# 完整实践记录\n\n'+('适用条件与限制。'.repeat(60))+'\n\n**全文末尾的验证结论**'
 const data={...props(),items:[{...items[0],content},items[1]]}
 render(<KnowledgePage {...data}/>);
 const first=screen.getByRole('article',{name:items[0].title}),second=screen.getByRole('article',{name:items[1].title})
 expect(within(first).getByRole('heading',{name:items[0].title})).toBeInTheDocument()
 expect(within(second).getByRole('heading',{name:items[1].title})).toBeInTheDocument()
 fireEvent.click(within(first).getByLabelText(`选择 ${items[0].title}`))
 const read=within(first).getByRole('button',{name:`阅读全文 ${items[0].title}`});read.focus();fireEvent.click(read)
 const dialog=screen.getByRole('dialog');expect(within(dialog).getByRole('document',{name:'知识正文'})).toHaveTextContent('全文末尾的验证结论')
 expect(within(dialog).getByRole('heading',{name:'完整实践记录'})).toBeInTheDocument()
 fireEvent.keyDown(document,{key:'Escape'})
 expect(screen.queryByRole('dialog')).not.toBeInTheDocument();expect(read).toHaveFocus()
 expect(within(first).getByLabelText(`选择 ${items[0].title}`)).toBeChecked()
 expect(within(second).getByLabelText(`选择 ${items[1].title}`)).not.toBeChecked()
})

it('opens the exact source from the reader and keeps missing sources explicit',()=>{
 const onOpenSource=vi.fn()
 render(<KnowledgePage {...props()} onOpenSource={onOpenSource} hasSource={item=>item.id===items[0].id}/>);
 expect(within(screen.getByRole('article',{name:items[1].title})).getByText('外部导入')).toBeInTheDocument()
 fireEvent.click(screen.getByRole('button',{name:`阅读全文 ${items[0].title}`}))
 fireEvent.click(within(screen.getByRole('dialog')).getByRole('button',{name:'来源任务'}))
 expect(onOpenSource).toHaveBeenCalledWith(items[0]);expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
})
