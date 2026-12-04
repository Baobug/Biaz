import {fireEvent,render,screen,waitFor} from '@testing-library/react'
import {afterEach,expect,it,vi} from 'vitest'
import RuntimeDefaults from './RuntimeDefaults'
import type {DefaultsStatus} from './RuntimeSettings'
afterEach(()=>vi.unstubAllGlobals())

it('retains the concrete host-tool failure after the stream completes',()=>{
 render(<RuntimeDefaults busy={false} onDetect={vi.fn()} onEdit={vi.fn()} progress={[{phase:'complete',message:'配置结束，Frida 安装失败',completed:1,total:1,tool_id:'frida',tool_state:'failed',missing_tools:[{id:'frida',name:'frida',available:false,diagnostic:'DLL load failed: synthetic Frida module unavailable'}]}]}/> )
 expect(screen.getByText('安装失败')).toBeInTheDocument()
 expect(screen.getByText('查看失败原因')).toBeInTheDocument()
 expect(screen.getByText('DLL load failed: synthetic Frida module unavailable')).toBeInTheDocument()
})

it.each(['/Users/fixture/Baiz/work/tools',String.raw`D:\Baiz\work\tools`])('shows the exact tool directory and opens the host-selected folder: %s',async(path)=>{
 const fetcher=vi.fn(async()=>new Response(JSON.stringify({opened:true,path}),{status:200}));vi.stubGlobal('fetch',fetcher)
 const status:DefaultsStatus={version:32,jadx_cli_ready:false,toolchain:{tools:[]},items:[],tools_directory:path,tools_directory_available:true}
 render(<RuntimeDefaults status={status} busy={false} onDetect={vi.fn()} onEdit={vi.fn()}/>)
 expect(screen.getByText(path)).toBeVisible()
 fireEvent.click(screen.getByRole('button',{name:'打开目录'}))
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/runtime/tools-directory/open',expect.objectContaining({method:'POST',body:'{}'})))
 expect(await screen.findByText('已打开工具目录')).toBeVisible()
})
it('explains uncreated tool folders and preserves old-host compatibility',()=>{
 const base:DefaultsStatus={version:32,jadx_cli_ready:false,toolchain:{tools:[]},items:[]}
 const view=render(<RuntimeDefaults status={{...base,tools_directory:'/fixture/work/tools',tools_directory_available:false,tools_directory_error:'工具目录尚未生成，安装工具后会自动创建'}} busy={false} onDetect={vi.fn()} onEdit={vi.fn()}/>)
 expect(screen.getByRole('button',{name:'打开目录'})).toBeDisabled()
 expect(screen.getByText('工具目录尚未生成，安装工具后会自动创建')).toBeVisible()
 view.rerender(<RuntimeDefaults status={base} busy={false} onDetect={vi.fn()} onEdit={vi.fn()}/>)
 expect(screen.queryByRole('region',{name:'工具安装目录'})).not.toBeInTheDocument()
})
