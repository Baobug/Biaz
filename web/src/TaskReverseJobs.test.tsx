import {fireEvent,render,screen,waitFor} from '@testing-library/react'
import {expect,it,vi} from 'vitest'
import TaskReverseJobs from './TaskReverseJobs'

it('shows resource lane, cache source, elapsed time and OOM separately',async()=>{
 vi.stubGlobal('fetch',vi.fn(async()=>({ok:true,json:async()=>({jobs:[{id:'index',tool:'dex_index',status:'completed',lane:'light',cache_hit:true,cache_scope:'sample',created_at:'2026-10-24T00:00:00Z',elapsed_ms:1200,output_directory:'artifacts/index',log_file:'index.log'},{id:'full',tool:'jadx',status:'partial',lane:'heavy',error_kind:'oom',error:'保留部分源码',progress:30,progress_total:100,created_at:'2026-10-24T00:00:00Z',wait_ms:60000,elapsed_ms:100000,output_directory:'artifacts/full',log_file:'jadx.log'}]})})))
 render(<TaskReverseJobs taskId="task1" running={false}/>);
 await waitFor(()=>expect(screen.getByText(/2 项作业/)).toBeInTheDocument())
 expect(screen.getByText('1 项异常')).toBeInTheDocument();expect(screen.queryByRole('list')).not.toBeInTheDocument()
 fireEvent.click(screen.getByText('离线工具作业'));await screen.findByRole('list')
 expect(screen.getByText(/样本缓存/)).toBeInTheDocument();expect(screen.getByText(/内存不足：保留部分源码/)).toBeInTheDocument();expect(screen.getByText(/30\/100 \(30%\)/)).toBeInTheDocument()
})
it('clears the previous task results when changing task',async()=>{
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>({ok:true,json:async()=>({jobs:path.includes('first')?[{id:'old',tool:'jadx',status:'completed',output_directory:'old-output',log_file:'old-log'}]:[]})})))
 const view=render(<TaskReverseJobs taskId="first" running={false}/>);await screen.findByText(/1 项作业/);fireEvent.click(screen.getByText('离线工具作业'));await screen.findByRole('heading',{name:'jadx'});fireEvent.click(screen.getByText('查看输出与日志'));await screen.findByText('old-output');view.rerender(<TaskReverseJobs taskId="second" running={false}/>);await waitFor(()=>expect(screen.queryByText('old-output')).not.toBeInTheDocument())
})
it('collapses job details by default while keeping the anomaly count visible',async()=>{
 const jobs=Array.from({length:9},(_,i)=>({id:`job-${i}`,tool:`fixture-${i}`,status:i===0?'failed':'completed',error:i===0?'合成错误，不应折叠隐藏':'',output_directory:`artifacts/job-${i}`,log_file:`job-${i}.log`}))
 vi.stubGlobal('fetch',vi.fn().mockResolvedValue({ok:true,json:async()=>({jobs})}))
 render(<TaskReverseJobs taskId="task" running={false}/>)
 await screen.findByText('1 项异常')
 expect(screen.queryByText('合成错误，不应折叠隐藏')).not.toBeInTheDocument()
 fireEvent.click(screen.getByText('离线工具作业'));await screen.findByText('合成错误，不应折叠隐藏')
 expect(screen.getAllByRole('listitem')).toHaveLength(6)
 expect(screen.queryByText('artifacts/job-0')).not.toBeInTheDocument()
 fireEvent.click(screen.getByRole('button',{name:'再显示 3 项作业'}))
 expect(screen.getAllByRole('listitem')).toHaveLength(9)
 fireEvent.click(screen.getByText('离线工具作业'));await waitFor(()=>expect(screen.queryByRole('list')).not.toBeInTheDocument())
})
