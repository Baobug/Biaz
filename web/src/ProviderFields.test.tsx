import { useState } from 'react'
import { act,fireEvent,render,screen,waitFor,within } from '@testing-library/react'
import { describe,expect,it,vi } from 'vitest'
import ProviderFields from './ProviderFields'
import type { RuntimeItem } from './RuntimeSettings'
function Editor({initial={},editing=false,existingIds=[]}:{initial?:Partial<RuntimeItem>;editing?:boolean;existingIds?:string[]}={}){const[draft,setDraft]=useState<RuntimeItem>({id:'test',name:'Test',enabled:true,base_url:'https://model.example.test/v1',api_format:'chat_completions',...initial}),[token,setToken]=useState(''),[clear,setClear]=useState(false);return <><output aria-label="配置草稿">{JSON.stringify(draft)}</output><ProviderFields existingIds={existingIds} draft={draft} onChange={patch=>setDraft(value=>({...value,...patch}))} token={token} onToken={setToken} editing={editing} clearToken={clear} onClearToken={setClear}/></>}
describe('provider setup',()=>{
 it('uses reported model caps for the draft and subsequent form validation', async () => {
  const models = [
   {id:'small-window', context_window:32768, max_output_tokens:16384},
   {id:'small-output', context_window:65536, max_output_tokens:4096},
   {id:'unknown-limits', context_window:512, max_output_tokens:-1},
  ]
  vi.stubGlobal('fetch', vi.fn(async (path:string) => jsonResponse(path.includes('presets') ? {presets:[]} : {models})))
  render(<Editor initial={{context_window:128000, max_output_tokens:12000}}/>)
  fireEvent.change(screen.getByLabelText('API Key'), {target:{value:'fixture'}})
  fireEvent.click(screen.getByRole('button', {name:'一键获取模型列表'}))
  const select = await screen.findByLabelText('已获取模型')
  const windowInput = screen.getByLabelText<HTMLInputElement>('上下文窗口 tokens（可选）')
  const outputInput = screen.getByLabelText<HTMLInputElement>('最大输出 tokens（可选）')

  fireEvent.change(select, {target:{value:'small-window'}})
  expect(windowInput).toHaveValue(32768)
  expect(windowInput.validity.valid).toBe(true)
  expect(outputInput).toHaveValue(12000)
  expect(screen.getByText('模型报告的上下文窗口上限为 32768 tokens。')).toBeInTheDocument()
  expect(screen.getByText('模型报告的输出上限为 16384 tokens。')).toBeInTheDocument()

  fireEvent.change(select, {target:{value:'small-output'}})
  expect(windowInput).toHaveValue(32768)
  expect(outputInput).toHaveValue(4096)
  fireEvent.change(windowInput, {target:{value:'65537'}})
  fireEvent.change(outputInput, {target:{value:'4097'}})
  expect(windowInput.validity.rangeOverflow).toBe(true)
  expect(outputInput.validity.rangeOverflow).toBe(true)

  fireEvent.change(select, {target:{value:'unknown-limits'}})
  expect(windowInput).toHaveValue(65537)
  expect(outputInput).toHaveValue(4097)
  expect(windowInput.validity.valid).toBe(true)
  expect(outputInput.validity.valid).toBe(true)
  expect(screen.queryByText(/模型报告的.*上限/)).not.toBeInTheDocument()
 })
 it('fetches a model list only on request and preserves a manually editable ID',async()=>{
  const fetcher=vi.fn(async(path:string)=>({ok:true,json:async()=>path.includes('presets')?{presets:[]}:{models:[{id:'synthetic-model',name:'Synthetic',context_window:32000}],truncated:false}} as Response));vi.stubGlobal('fetch',fetcher);render(<Editor/>);
  expect(fetcher.mock.calls.some(([path])=>path.includes('/models'))).toBe(false)
  fireEvent.change(screen.getByLabelText('API Key'),{target:{value:'synthetic-only-key'}})
  fireEvent.click(screen.getByRole('button',{name:'一键获取模型列表'}));await screen.findByLabelText('已获取模型')
  fireEvent.change(screen.getByLabelText('已获取模型'),{target:{value:'synthetic-model'}})
  expect(screen.getByLabelText('模型 ID')).toHaveValue('synthetic-model');expect(screen.getByLabelText('上下文窗口 tokens（可选）')).toHaveValue(32000)
  fireEvent.change(screen.getByLabelText('模型 ID'),{target:{value:'manual-model'}});expect(screen.getByLabelText('模型 ID')).toHaveValue('manual-model')
 })
 it('imports an Anthropic environment configuration as an unsaved draft',async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>({ok:true,json:async()=>({presets:[]})} as Response)));render(<Editor/>);fireEvent.click(screen.getByRole('button',{name:'导入 JSON 配置'}))
  fireEvent.change(screen.getByLabelText('模型配置 JSON'),{target:{value:JSON.stringify({name:'Claude test',settingsConfig:{env:{ANTHROPIC_BASE_URL:'https://claude.example.test/v1',ANTHROPIC_AUTH_TOKEN:'synthetic-key',ANTHROPIC_MODEL:'synthetic-claude'}}})}})
  fireEvent.click(screen.getByRole('button',{name:'读取配置'}))
  expect(screen.getByLabelText('Base URL')).toHaveValue('https://claude.example.test/v1');expect(screen.getByLabelText('API 协议')).toHaveValue('anthropic_messages');expect(screen.getByLabelText('API Key')).toHaveValue('synthetic-key');expect(screen.getByLabelText('模型 ID')).toHaveValue('synthetic-claude')
  await waitFor(()=>expect(screen.queryByLabelText('模型配置 JSON')).not.toBeInTheDocument())
 })
})

const templates=[
 {id:'glm',name:'智谱 GLM',short_name:'GLM',base_url:'https://open.bigmodel.cn/api/paas/v4',api_format:'chat_completions',auth_mode:'bearer',featured:true},
 {id:'deepseek',name:'DeepSeek',short_name:'DeepSeek',base_url:'https://api.deepseek.com',api_format:'chat_completions',auth_mode:'bearer',featured:true},
 {id:'openai',name:'OpenAI / GPT',short_name:'GPT',base_url:'https://api.openai.com/v1',api_format:'responses',auth_mode:'bearer',featured:true},
 {id:'xai',name:'xAI / Grok',short_name:'Grok',base_url:'https://api.x.ai/v1',api_format:'responses',auth_mode:'bearer',featured:true},
 {id:'qwen',name:'阿里百炼 / Qwen',short_name:'Qwen',base_url:'https://dashscope.aliyuncs.com/compatible-mode/v1',api_format:'chat_completions',auth_mode:'bearer',featured:true},
]
const jsonResponse=(value:unknown)=>({ok:true,json:async()=>value}) as Response
const addedTemplates=[
 {id:'kimi',name:'Kimi / Moonshot 通用 API',short_name:'Kimi',base_url:'https://api.moonshot.cn/v1',api_format:'chat_completions',auth_mode:'bearer',featured:true,billing_mode:'usage'},
 {id:'glm-coding-plan',name:'智谱 GLM Coding Plan',short_name:'GLM Coding Plan',base_url:'https://open.bigmodel.cn/api/coding/paas/v4',api_format:'chat_completions',auth_mode:'bearer',featured:true,billing_mode:'subscription'},
 {id:'qwen-coding-plan',name:'Qwen / 百炼 Coding Plan',short_name:'Qwen Coding Plan',base_url:'https://coding.dashscope.aliyuncs.com/v1',api_format:'chat_completions',auth_mode:'bearer',featured:true,billing_mode:'subscription'},
 {id:'kimi-code',name:'Kimi Code 会员',short_name:'Kimi Code',base_url:'https://api.kimi.com/coding/v1',api_format:'responses',auth_mode:'bearer',featured:true,billing_mode:'subscription'},
]

function quickTemplateSelector() {
 return screen.getByRole('combobox', {name: '快速接入模板'})
}

function chooseTemplate(id: string) {
 fireEvent.change(quickTemplateSelector(), {target: {value: id}})
}

it('groups templates by billing mode and fills distinct endpoints without using a saved key', async () => {
 const fetcher = vi.fn(async () => jsonResponse({presets: [...templates, ...addedTemplates]}))
 vi.stubGlobal('fetch', fetcher)
 render(<Editor/>)
 const select = quickTemplateSelector()
 const usage = within(select).getByRole('group', {name: '通用 API · 按量计费'})
 const subscription = within(select).getByRole('group', {name: 'Coding Plan / 会员订阅'})
 for (const preset of addedTemplates) {
  const group = preset.billing_mode === 'subscription' ? subscription : usage
  const protocol = preset.api_format === 'responses' ? 'Responses' : 'Chat API'
  expect(within(group).getByRole('option', {name: preset.short_name + ' · ' + protocol})).toHaveValue(preset.id)
  fireEvent.change(screen.getByLabelText('API Key'), {target: {value: 'synthetic-previous-vendor-key'}})
  chooseTemplate(preset.id)
  expect(select).toHaveValue(preset.id)
  expect(screen.getByLabelText('Base URL')).toHaveValue(preset.base_url)
  expect(screen.getByLabelText('API 协议')).toHaveValue(preset.api_format)
  expect(screen.getByLabelText('API Key')).toHaveValue('')
 }
 expect(fetcher).toHaveBeenCalledTimes(1)
})

it('exports the coding template as an unsaved JSON draft with an empty credential',async()=>{
 vi.stubGlobal('fetch',vi.fn(async()=>jsonResponse({presets:[...templates,...addedTemplates]})));render(<Editor initial={{id:'',name:''}}/>);
 chooseTemplate('glm-coding-plan');fireEvent.change(screen.getByLabelText('API Key'),{target:{value:'synthetic-plan-key'}});fireEvent.click(screen.getByRole('button',{name:'导入 JSON 配置'}));const text=(screen.getByLabelText('模型配置 JSON') as HTMLTextAreaElement).value
 expect(JSON.parse(text)).toMatchObject({vendor:'glm-coding-plan',base_url:'https://open.bigmodel.cn/api/coding/paas/v4',api_key:'',model:''});expect(text).not.toContain('synthetic-plan-key')
})

describe('featured provider templates',()=>{
 it('shows the five priority templates and fills connection parameters without saving or making model calls', async () => {
  const fetcher = vi.fn(async () => jsonResponse({presets:templates}))
  vi.stubGlobal('fetch', fetcher)
  render(<Editor/>)
  const select = quickTemplateSelector()
  expect(select).toHaveValue('')
  expect(within(select).getByRole('option', {name: '请选择模板'})).toBeDisabled()
  const usage = within(select).getByRole('group', {name: '通用 API · 按量计费'})
  expect(within(usage).getAllByRole('option').slice(0,5).map(option => option.textContent)).toEqual([
   'GLM · Chat API', 'DeepSeek · Chat API', 'GPT · Responses', 'Grok · Responses', 'Qwen · Chat API',
  ])
  for (const template of templates) {
   chooseTemplate(template.id)
   expect(select).toHaveValue(template.id)
   expect(screen.getByLabelText('Base URL')).toHaveValue(template.base_url)
   expect(screen.getByLabelText('API 协议')).toHaveValue(template.api_format)
   expect(screen.getByLabelText('鉴权方式')).toHaveValue('bearer')
  }
  expect(fetcher).toHaveBeenCalledTimes(1)
 })

 it('clears stale model, token and token limits on switch while preserving user-defined identity',async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>jsonResponse({presets:templates})));render(<Editor initial={{model:'old-model',context_window:64000,max_output_tokens:9000}}/>);
  fireEvent.change(screen.getByLabelText('API Key'),{target:{value:'synthetic-old-key'}})
  chooseTemplate('glm')
  expect(screen.getByLabelText('API Key')).toHaveValue('');expect(screen.getByLabelText('模型 ID')).toHaveValue('');expect(screen.getByLabelText('上下文窗口 tokens（可选）')).toHaveValue(null)
  const draft=JSON.parse(screen.getByLabelText('配置草稿').textContent!)
  expect(draft.id).toBe('test');expect(draft.name).toBe('Test');expect(draft.max_output_tokens).toBe(0)
  fireEvent.change(screen.getByLabelText('API Key'),{target:{value:'synthetic-current-key'}});fireEvent.change(screen.getByLabelText('模型 ID'),{target:{value:'chosen-model'}})
  chooseTemplate('glm')
  expect(screen.getByLabelText('API Key')).toHaveValue('synthetic-current-key');expect(screen.getByLabelText('模型 ID')).toHaveValue('chosen-model')
 })
 it('keeps the selector in sync with manually edited connection parameters', () => {
  vi.stubGlobal('fetch', vi.fn(async () => jsonResponse({presets: templates})))
  render(<Editor initial={{vendor: 'glm', base_url: templates[0].base_url, auth_mode: 'bearer'}} editing/>)
  const select = quickTemplateSelector()
  expect(select).toHaveValue('glm')
  fireEvent.change(screen.getByLabelText('Base URL'), {target: {value: 'https://custom.example.test/v1'}})
  expect(select).toHaveValue('')
  expect(screen.getByLabelText('服务商')).toHaveValue('glm')
  chooseTemplate('glm')
  expect(select).toHaveValue('glm')
  expect(screen.getByLabelText('Base URL')).toHaveValue(templates[0].base_url)
 })

 it('generates editable template JSON without copying an entered secret',async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>jsonResponse({presets:templates})));render(<Editor initial={{id:'',name:''}}/>);
  chooseTemplate('xai');fireEvent.change(screen.getByLabelText('API Key'),{target:{value:'synthetic-private-key'}})
  fireEvent.click(screen.getByRole('button',{name:'导入 JSON 配置'}))
  const input=screen.getByLabelText('模型配置 JSON') as HTMLTextAreaElement
  expect(JSON.parse(input.value)).toMatchObject({vendor:'xai',base_url:'https://api.x.ai/v1',api_format:'responses',api_key:'',model:''})
  expect(input.value).not.toContain('synthetic-private-key')
  chooseTemplate('qwen')
  expect(JSON.parse(input.value).vendor).toBe('qwen')
  fireEvent.click(screen.getByRole('button',{name:'读取配置'}))
  expect(JSON.parse(screen.getByLabelText('配置草稿').textContent!).id).toBe('qwen')
 })
 it('ignores a model list returned after switching to a different template',async()=>{
  let finish:(value:Response)=>void=()=>{}
  vi.stubGlobal('fetch',vi.fn((path:string)=>path.includes('presets')?Promise.resolve(jsonResponse({presets:templates})):new Promise<Response>(resolve=>{finish=resolve})))
  render(<Editor/>);chooseTemplate('glm');fireEvent.change(screen.getByLabelText('API Key'),{target:{value:'synthetic-key'}})
  fireEvent.click(screen.getByRole('button',{name:'一键获取模型列表'}));chooseTemplate('deepseek')
  await act(async()=>{finish(jsonResponse({models:[{id:'stale-glm-model'}],truncated:false}))})
  expect(screen.queryByLabelText('已获取模型')).not.toBeInTheDocument();expect(screen.getByLabelText('Base URL')).toHaveValue('https://api.deepseek.com')
 })
 it('keeps an existing provider ID when applying a different vendor template',async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>jsonResponse({presets:templates})));render(<Editor initial={{id:'openai',name:'团队模型'}} editing/>);
  chooseTemplate('qwen')
  const draft=JSON.parse(screen.getByLabelText('配置草稿').textContent!);expect(draft.id).toBe('openai');expect(draft.name).toBe('团队模型');expect(draft.vendor).toBe('qwen')
 })
})

it('assigns a free provider ID when a template already exists',async()=>{
 vi.stubGlobal('fetch',vi.fn(async()=>jsonResponse({presets:templates})));render(<Editor initial={{id:'',name:''}} existingIds={['glm','glm-2','xai']}/>);
 chooseTemplate('glm');expect(JSON.parse(screen.getByLabelText('配置草稿').textContent!).id).toBe('glm-3')
 chooseTemplate('xai');expect(JSON.parse(screen.getByLabelText('配置草稿').textContent!).id).toBe('xai-2')
})
