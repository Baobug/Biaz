import {act,fireEvent,render,screen,waitFor} from '@testing-library/react'
import {expect,it,vi} from 'vitest'
import AssetsPage from './AssetsPage'
import type {EndpointCatalog} from './types'

const catalog:EndpointCatalog={items:[
 {id:'e1',project_id:'p1',host:'api.example.com',method:'GET',path:'/api/user/profile',scheme:'https',source:'traffic',status_code:200,tasks:['t1'],findings:['f1'],features:['ft2'],evidence_ids:[],tested_at:'2026-10-27T10:00:00Z',tested_source:'feature',first_seen:'2026-10-27T09:00:00Z',last_seen:'2026-10-27T12:00:00Z'},
 {id:'e2',project_id:'p1',host:'gw.example.com',method:'POST',path:'/api/order/submit',scheme:'https',source:'decompile',title:'提交订单',status_code:0,tasks:['t1'],findings:[],features:['ft1'],evidence_ids:[],first_seen:'2026-10-27T09:00:00Z',last_seen:'2026-10-27T11:00:00Z'},
],summary:{total:2,tested:1,untested:1}}

it('renders host-computed coverage summary and per-endpoint tested badges',async()=>{
 const fetcher=vi.fn(async()=>({ok:true,json:async()=>catalog}));vi.stubGlobal('fetch',fetcher)
 render(<AssetsPage projectId="p1"/>)
 expect(await screen.findByText('api.example.com')).toBeInTheDocument()
 expect(screen.getByText('2')).toBeInTheDocument()
 expect(screen.getByText('已执行检查',{selector:'span.assets-tested-badge'})).toBeInTheDocument()
 expect(screen.getByText('待检查',{selector:'span.assets-untested-badge'})).toBeInTheDocument()
 expect(screen.getByText('/api/order/submit')).toBeInTheDocument()
 expect(screen.getByText('gw.example.com')).toBeInTheDocument()
 expect(screen.getByText('提交订单')).toBeInTheDocument()
 expect(screen.getByText('反编译')).toBeInTheDocument()
 expect(screen.getByText('流量')).toBeInTheDocument()
 expect(screen.getByText('2 项')).toBeInTheDocument()
 expect(screen.getByText('1 项')).toBeInTheDocument()
 expect(screen.getByTitle('发现 1 · 功能 1')).toBeInTheDocument()
})

it('passes the search keyword and tested filter to the catalog query',async()=>{
 const fetcher=vi.fn(async()=>({ok:true,json:async()=>({items:[],summary:{total:0,tested:0,untested:0}})}));vi.stubGlobal('fetch',fetcher)
 render(<AssetsPage projectId="p1"/>)
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/endpoints?project_id=p1',expect.anything()))
 fireEvent.change(screen.getByLabelText('搜索端点'),{target:{value:'order'}})
 fireEvent.change(screen.getByLabelText('检查状态筛选'),{target:{value:'false'}})
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/endpoints?project_id=p1&q=order&tested=false',expect.anything()))
 expect(await screen.findByText('没有符合筛选条件的端点')).toBeInTheDocument()
})

it('paginates beyond the first page and resets pagination when filtering',async()=>{
 const fetcher=vi.fn(async(path:string)=>({ok:true,json:async()=>({...catalog,items:[catalog.items[path.includes('offset=200')?1:0]],matched:201,offset:path.includes('offset=200')?200:0,next_offset:path.includes('offset=200')?null:200})}));vi.stubGlobal('fetch',fetcher)
 render(<AssetsPage projectId="p1"/>)
 await waitFor(()=>expect(screen.getByRole('button',{name:'下一页'})).toBeEnabled())
 fireEvent.click(screen.getByRole('button',{name:'下一页'}))
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/endpoints?project_id=p1&offset=200',expect.anything()))
 expect(await screen.findByText('gw.example.com')).toBeInTheDocument()
 expect(screen.getByRole('button',{name:'下一页'})).toBeDisabled()
 fireEvent.change(screen.getByLabelText('搜索端点'),{target:{value:'profile'}})
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/endpoints?project_id=p1&q=profile',expect.anything()))
 expect(screen.getByRole('button',{name:'上一页'})).toBeDisabled()
})

it('does not overwrite a new filter with an old delayed response',async()=>{
 let release!:(value:unknown)=>void
 const delayed=new Promise(resolve=>{release=resolve})
 const fetcher=vi.fn((path:string)=>path.includes('q=orders')?Promise.resolve({ok:true,json:async()=>({...catalog,items:[catalog.items[1]],matched:1,next_offset:null})}):delayed)
 vi.stubGlobal('fetch',fetcher)
 render(<AssetsPage projectId="p1"/>)
 fireEvent.change(screen.getByLabelText('搜索端点'),{target:{value:'orders'}})
 expect(await screen.findByText('gw.example.com')).toBeInTheDocument()
 await act(async()=>{release({ok:true,json:async()=>catalog});await delayed})
 expect(screen.queryByText('api.example.com')).not.toBeInTheDocument()
})

it('uses the selected task for independent coverage instead of project history',async()=>{
 const fetcher=vi.fn(async()=>({ok:true,json:async()=>({...catalog,items:[],summary:{total:1,tested:0,untested:1},matched:0,next_offset:null})}));vi.stubGlobal('fetch',fetcher)
 render(<AssetsPage projectId="p1" taskId="task-current"/>)
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/endpoints?project_id=p1&task_id=task-current',expect.anything()))
 expect(screen.getByText(/本任务检查单独核对/)).toBeInTheDocument()
})
