import {fireEvent,render,screen,waitFor} from '@testing-library/react'
import {describe,expect,it,vi} from 'vitest'
import RuntimeSettings,{type RuntimeConfig} from './RuntimeSettings'
const response=(data:unknown)=>({ok:true,status:200,json:async()=>data}) as Response
function setup(){
 const cfg:RuntimeConfig={providers:[{id:'local',name:'Local Provider',enabled:true,base_url:'https://provider.invalid/v1',api_format:'chat_completions',model:'fixture',credential_configured:true,token:'synthetic-provider-key-original'}],mcp:[{id:'remote',name:'Remote MCP',enabled:true,transport:'http',url:'http://127.0.0.1:9999/mcp',credential_configured:true,token:'synthetic-MCP-bearer-original'},{id:'stdio',name:'Process MCP',enabled:true,transport:'stdio',command:'fixture-mcp',environment_keys:['SERVICE_TOKEN'],environment:{SERVICE_TOKEN:'synthetic-environment-original'}}],agents:[],skills:[]}
 const fetcher=vi.fn(async(path:string,init?:RequestInit)=>{
  if(path==='/api/runtime/config')return response(cfg)
  if(path.startsWith('/api/runtime/config/providers/')&&init?.method==='PUT'){
   const input=JSON.parse(String(init.body));const saved={...cfg.providers[0],...input,token:input.clear_token?'':input.token,credential_configured:!input.clear_token};cfg.providers[0]=saved;return response(saved)
  }
  if(path==='/api/runtime/status')return response({available:true,version:'native synthetic'})
  if(path==='/api/runtime/defaults')return response({version:22,items:[],toolchain:{tools:[]},warnings:[]})
  return response({})
 });vi.stubGlobal('fetch',fetcher);return fetcher
}
describe('local original credential values',()=>{
 it('shows the saved API key without password masking and keeps it after save',async()=>{
  const fetcher=setup();render(<RuntimeSettings/>)
  const key=await screen.findByLabelText('API Key')
  await waitFor(()=>expect(key).toHaveValue('synthetic-provider-key-original'))
  expect(key).toHaveAttribute('type','text');expect(key).toHaveAttribute('spellcheck','false')
  fireEvent.click(screen.getByRole('button',{name:'保存配置'}))
  await screen.findByText('配置已保存。新建任务时会固定一份快照。')
  expect(key).toHaveValue('synthetic-provider-key-original')
  fireEvent.click(screen.getByRole('checkbox',{name:'清除已保存的凭证'}))
  fireEvent.click(screen.getByRole('button',{name:'保存配置'}))
  await waitFor(()=>expect(fetcher.mock.calls.filter(([p,i])=>p.includes('/providers/')&&i?.method==='PUT')).toHaveLength(2))
  await waitFor(()=>expect(key).toHaveValue(''))
 })
 it('shows original MCP bearer and environment values when reopening configurations',async()=>{
  setup();render(<RuntimeSettings/>);await screen.findByLabelText('API Key')
  fireEvent.click(screen.getByRole('tab',{name:/MCP 工具/}))
  fireEvent.click(screen.getByRole('button',{name:/Remote MCP/}))
  const token=screen.getByLabelText('Bearer Token（可选）')
  expect(token).toHaveAttribute('type','text');expect(token).toHaveValue('synthetic-MCP-bearer-original')
  fireEvent.click(screen.getByRole('button',{name:/Process MCP/}))
  expect(JSON.parse(String((screen.getByLabelText(/环境变量 JSON（可选）/) as HTMLTextAreaElement).value))).toEqual({SERVICE_TOKEN:'synthetic-environment-original'})
 })
})
