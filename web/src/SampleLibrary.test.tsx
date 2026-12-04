import {fireEvent,render,screen,waitFor,within} from '@testing-library/react'
import {expect,it,vi} from 'vitest'
import SampleLibrary from './SampleLibrary'
import TokenUsageSummary from './TokenUsageSummary'
import type {Sample} from './types'
const sample:Sample={id:'s',name:'sample.apk',platform:'android',size:123,sha256:'synthetic',created_at:'2026-10-23T00:00:00Z'}
it('renames without changing sample identity and provides an original download',async()=>{
 const fetcher=vi.fn(async()=>({ok:true,json:async()=>({...sample,name:'renamed.apk'})}));vi.stubGlobal('fetch',fetcher)
 const changed=vi.fn(async()=>{});render(<SampleLibrary items={[sample]} onChanged={changed} onCreateTask={vi.fn()}/>);
 expect(screen.getByRole('link',{name:'下载'})).toHaveAttribute('href','/api/samples/s/download')
 fireEvent.click(screen.getByRole('button',{name:'重命名 sample.apk'}));const dialog=screen.getByRole('dialog');fireEvent.change(within(dialog).getByLabelText('样本名称'),{target:{value:'renamed.apk'}});fireEvent.click(within(dialog).getByRole('button',{name:'保存名称'}))
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/samples/s',expect.objectContaining({method:'PUT',body:'{"name":"renamed.apk"}'})));expect(changed).toHaveBeenCalledOnce()
})
it('requires concrete deletion confirmation and keeps a referenced sample visible',async()=>{
 const fetcher=vi.fn(async()=>({ok:false,json:async()=>({error:'样本正被任务引用'})}));vi.stubGlobal('fetch',fetcher)
 render(<SampleLibrary items={[sample]} onChanged={vi.fn(async()=>{})} onCreateTask={vi.fn()}/>);
 fireEvent.click(screen.getByRole('button',{name:'删除样本 sample.apk'}));expect(fetcher).not.toHaveBeenCalled();fireEvent.click(within(screen.getByRole('dialog')).getByRole('button',{name:'确认删除样本'}))
 expect(await screen.findByRole('alert')).toHaveTextContent('样本正被任务引用');expect(screen.getByRole('heading',{name:'sample.apk'})).toBeInTheDocument()
})
it('surfaces the parsed version next to the sample name and omits the badge without one',()=>{
 const versioned:Sample={...sample,version_name:'3.2.1'}
 const {rerender}=render(<SampleLibrary items={[versioned]} onChanged={vi.fn(async()=>{})} onCreateTask={vi.fn()}/>)
 expect(screen.getByText('v3.2.1')).toBeInTheDocument()
 rerender(<SampleLibrary items={[sample]} onChanged={vi.fn(async()=>{})} onCreateTask={vi.fn()}/>)
 expect(screen.queryByText(/^v/)).not.toBeInTheDocument()
})
it('shows reported totals without adding cached tokens twice and distinguishes unknown usage',()=>{
 const {rerender}=render(<TokenUsageSummary usage={{input_tokens:100,output_tokens:20,cached_input_tokens:60,reasoning_output_tokens:0,total_tokens:120,reported:true}}/>);
 expect(screen.getByTitle('120 Tokens')).toHaveTextContent('120');expect(screen.getByText('缓存输入')).toBeInTheDocument()
 rerender(<TokenUsageSummary/>);expect(screen.getByText('尚无上报')).toBeInTheDocument()
})
