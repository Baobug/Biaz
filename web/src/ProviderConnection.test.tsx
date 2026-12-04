import {useState} from 'react'
import {act,fireEvent,render,screen,waitFor} from '@testing-library/react'
import {expect,it,vi} from 'vitest'
import ProviderFields from './ProviderFields'
import RuntimeSettings,{type RuntimeItem} from './RuntimeSettings'

const response=(value:unknown)=>({ok:true,status:200,json:async()=>value}) as Response
function Editor(){const[draft,setDraft]=useState<RuntimeItem>({id:'coding',name:'Coding',enabled:true,vendor:'glm-coding-plan',base_url:'https://open.bigmodel.cn/api/coding/paas/v4',api_format:'chat_completions',auth_mode:'bearer',model:'fixture',credential_configured:true});return <ProviderFields draft={draft} onChange={patch=>setDraft({...draft,...patch})} token="" onToken={vi.fn()} editing clearToken={false} onClearToken={vi.fn()}/>}

it('uses the dedicated Coding Plan address for each protocol',()=>{
 vi.stubGlobal('fetch',vi.fn(async()=>response({presets:[]})));render(<Editor/>);
 fireEvent.change(screen.getByLabelText('API 协议'),{target:{value:'responses'}})
 expect(screen.getByLabelText('Base URL')).toHaveValue('https://open.bigmodel.cn/api/v1')
 fireEvent.change(screen.getByLabelText('API 协议'),{target:{value:'anthropic_messages'}})
 expect(screen.getByLabelText('Base URL')).toHaveValue('https://open.bigmodel.cn/api/anthropic/v1')
 fireEvent.change(screen.getByLabelText('API 协议'),{target:{value:'chat_completions'}})
 expect(screen.getByLabelText('Base URL')).toHaveValue('https://open.bigmodel.cn/api/coding/paas/v4')
})

it('tests the selected saved model without claiming that a draft was saved',async()=>{
 const fetcher=vi.fn(async(path:string)=>response(path.includes('presets')?{presets:[]}:{ok:true,saved:false}));vi.stubGlobal('fetch',fetcher);render(<Editor/>);
 fireEvent.click(screen.getByRole('button',{name:'测试模型连接'}))
 await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/runtime/providers/test',expect.objectContaining({body:expect.stringContaining('"provider_id":"coding"')})))
 expect(await screen.findByText(/鉴权与模型访问已验证/)).toHaveTextContent('测试不会保存草稿')
 expect(fetcher.mock.calls.some(([path])=>path.includes('/config/providers/'))).toBe(false)
})

it('opens an existing saved provider after a settings reload while keeping its key hidden',async()=>{
 const saved={id:'saved',name:'已保存模型',enabled:true,model:'fixture',base_url:'https://provider.example.test/v1',api_format:'chat_completions',credential_configured:true}
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>response(path==='/api/runtime/config'?{providers:[saved],agents:[],mcp:[],skills:[]}:{presets:[]})))
 render(<RuntimeSettings/>);
 await waitFor(()=>expect(screen.getByLabelText('配置 ID')).toHaveValue('saved'))
 expect(screen.getByLabelText('配置 ID')).toBeDisabled();expect(screen.getByLabelText('API Key')).toHaveValue('')
 expect(screen.getByText(/API Key 已加密保存/)).toBeInTheDocument()
})

it('ignores a connection result after switching the selected model',async()=>{
 let finish:(value:Response)=>void=()=>{}
 vi.stubGlobal('fetch',vi.fn((path:string)=>path.includes('presets')?Promise.resolve(response({presets:[]})):new Promise<Response>(resolve=>{finish=resolve})));render(<Editor/>);
 fireEvent.click(screen.getByRole('button',{name:'测试模型连接'}))
 fireEvent.change(screen.getByLabelText('模型 ID'),{target:{value:'other-model'}})
 await act(async()=>{finish(response({ok:true}))})
 expect(screen.queryByText(/鉴权与模型访问已验证/)).not.toBeInTheDocument()
})

it('shows an invalid model-list response without crashing the provider editor',async()=>{
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>response(path.includes('presets')?{presets:[]}:{unexpected:true})));render(<Editor/>);
 fireEvent.click(screen.getByRole('button',{name:'一键获取模型列表'}))
 expect(await screen.findByRole('alert')).toHaveTextContent('模型列表响应无效')
 expect(screen.getByLabelText('模型 ID')).toBeInTheDocument()
})
