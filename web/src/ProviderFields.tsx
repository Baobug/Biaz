import {UIDisclosure} from './UIDisclosure'
import { useEffect, useRef, useState } from 'react'
import { api } from './api'
import { ActionButton } from './IntegrationUI'
import type { RuntimeItem } from './RuntimeSettings'
import { Icon } from './Icon'
import bundledPresets from 'virtual:baiz-provider-presets'

type Preset={billing_mode?:string;id:string;name:string;short_name?:string;base_url:string;api_format:string;auth_mode?:string;featured?:boolean;docs_url?:string;note?:string}
type Model={id:string;name?:string;context_window?:number;max_output_tokens?:number}
const maxContextWindow = 10_000_000
const maxOutputTokens = 1_000_000
function modelLimits(model?: Model) {
 const window = model?.context_window
 const output = model?.max_output_tokens
 return {
  window: window && Number.isInteger(window) && window >= 1000 && window <= maxContextWindow ? window : undefined,
  output: output && Number.isInteger(output) && output > 0 && output <= maxOutputTokens ? output : undefined,
 }
}
const templateGroups = [
 {id:'usage', label:'通用 API · 按量计费'},
 {id:'subscription', label:'Coding Plan / 会员订阅'},
]
const protocolNames: Record<string,string> = {
 responses:'Responses', chat_completions:'Chat API', anthropic_messages:'Anthropic Messages',
}
const record=(value:unknown):Record<string,unknown>=>value&&typeof value==='object'&&!Array.isArray(value)?value as Record<string,unknown>:{}
const first=(...values:unknown[])=>values.find(value=>typeof value==='string'&&value.trim()) as string|undefined

export default function ProviderFields({draft,onChange,token,onToken,editing,clearToken,onClearToken,existingIds=[]}:{existingIds?:string[];draft:RuntimeItem;onChange:(patch:Partial<RuntimeItem>)=>void;token:string;onToken:(value:string)=>void;editing:boolean;clearToken:boolean;onClearToken:(value:boolean)=>void}){
 const [presets,setPresets]=useState<Preset[]>(bundledPresets as Preset[]),[models,setModels]=useState<Model[]>([]),[filter,setFilter]=useState(''),[fetching,setFetching]=useState(false),[notice,setNotice]=useState(''),[error,setError]=useState(''),[importing,setImporting]=useState(false),[importText,setImportText]=useState('')
 const automaticId=useRef('')
 const [testing,setTesting]=useState(false),[connectionNotice,setConnectionNotice]=useState('')
 const sequence=useRef(0),signature=JSON.stringify([draft.id,draft.base_url,draft.api_format,draft.auth_mode,token,clearToken]),current=useRef(signature);current.current=signature
 const connectionSignature=JSON.stringify([signature,draft.model]),currentConnection=useRef(connectionSignature);currentConnection.current=connectionSignature
 useEffect(()=>{setTesting(false);setConnectionNotice('')},[connectionSignature])
 useEffect(()=>{let active=true;api<{presets:Preset[]}>('/api/runtime/provider-presets').then(data=>{if(active&&Array.isArray(data.presets))setPresets([...new Map([...data.presets,...bundledPresets as Preset[]].map(item=>[item.id,item])).values()])}).catch(()=>{if(active)setError('服务端预设暂不可用，仍可使用内置模板或手工填写')});return()=>{active=false;sequence.current++}},[])
 useEffect(()=>{sequence.current++;setModels([]);setFetching(false);setNotice('');setError('')},[signature])
 function isApplied(preset:Preset){return draft.vendor===preset.id&&(draft.base_url||'').replace(/\/$/,'')===preset.base_url&&(draft.api_format||'responses')===preset.api_format&&(draft.auth_mode||'auto')===(preset.auth_mode||'auto')}
 function templateJSON(preset:Preset){return JSON.stringify({name:preset.name,vendor:preset.id,base_url:preset.base_url,api_format:preset.api_format,auth_mode:preset.auth_mode||'auto',api_key:'',model:''},null,2)}
 function presetChanged(id:string){
  const preset=presets.find(item=>item.id===id);if(!preset)return
  if(importing)setImportText(templateJSON(preset))
  if(isApplied(preset))return
  sequence.current++;setModels([]);setFilter('');setFetching(false)
  let candidate=id==='custom'?'':id
  if(!editing&&candidate){let suffix=2;while(existingIds.includes(candidate))candidate=`${id}-${suffix++}`}
  const autoAssign=!editing&&(!draft.id||presets.some(item=>item.id===draft.id)||draft.id===automaticId.current)
  if(autoAssign)automaticId.current=candidate
  onChange({vendor:id,base_url:preset.base_url,api_format:preset.api_format,auth_mode:preset.auth_mode||'auto',model:'',context_window:0,max_output_tokens:0,...(autoAssign?{id:candidate}:{}),...(!draft.name||presets.some(item=>item.name===draft.name)?{name:preset.name}:{})})
  onToken('');onClearToken(false)
 }
 function toggleImport(){const opening=!importing;setImporting(opening);const preset=presets.find(item=>item.id===draft.vendor);setImportText(opening&&preset&&preset.id!=='custom'?templateJSON(preset):'')}

 async function fetchModels(){const version=++sequence.current,key=signature;setFetching(true);setError('');setNotice('');try{const data=await api<{models:Model[];truncated:boolean}>('/api/runtime/providers/models',{...(editing?{provider_id:draft.id}:{}),base_url:draft.base_url,api_format:draft.api_format||'responses',auth_mode:draft.auth_mode||'auto',token});if(sequence.current!==version||current.current!==key)return;if(!Array.isArray(data.models))throw new Error('模型列表响应无效，请检查 Baiz 后端及 API 协议');setModels(data.models);setFilter('');setNotice(data.models.length?`获取到 ${data.models.length} 个模型${data.truncated?'（列表达到分页上限）':''}，请选择或填写模型 ID。`:'服务未返回可用模型，可手工填写模型 ID。')}catch(error){if(sequence.current===version&&current.current===key)setError(error instanceof Error?error.message:'获取模型列表失败')}finally{if(sequence.current===version&&current.current===key)setFetching(false)}}
 async function testConnection(){const version=++sequence.current,key=connectionSignature;setTesting(true);setError('');setConnectionNotice('');try{const result=await api<{ok:boolean}>('/api/runtime/providers/test',{...(editing?{provider_id:draft.id}:{}),base_url:draft.base_url,api_format:draft.api_format||'responses',auth_mode:draft.auth_mode||'auto',token,model:draft.model});if(result.ok!==true)throw new Error('模型连接测试响应无效，请检查 Baiz 后端版本');if(sequence.current===version&&currentConnection.current===key)setConnectionNotice('连接成功，鉴权与模型访问已验证。测试不会保存草稿；如修改了表单，请点击“保存配置”。')}catch(error){if(sequence.current===version&&currentConnection.current===key)setError(error instanceof Error?error.message:'模型连接测试失败')}finally{if(sequence.current===version&&currentConnection.current===key)setTesting(false)}}
 function changeProtocol(format:string){
  const glmURLs:Record<string,string>={chat_completions:'https://open.bigmodel.cn/api/coding/paas/v4',responses:'https://open.bigmodel.cn/api/v1',anthropic_messages:'https://open.bigmodel.cn/api/anthropic/v1'}
  const base=(draft.base_url||'').replace(/\/$/,'')
  const coding=draft.vendor==='glm-coding-plan'||base===glmURLs.chat_completions
  onChange({api_format:format,auth_mode:coding?'bearer':'auto',...(coding?{vendor:'glm-coding-plan'}:{}),...(coding&&Object.values(glmURLs).includes(base)?{base_url:glmURLs[format]}:{})})
 }
 const hasOutputField = (draft.api_format || 'responses') !== 'responses'
 const limits = modelLimits(models.find(model => model.id === draft.model))
 function pickModel(id: string) {
  const model = models.find(item => item.id === id)
  if (!model) return
  const {window, output} = modelLimits(model)
  const patch: Partial<RuntimeItem> = {model: id}
  if (window) patch.context_window = Math.min(draft.context_window || window, window)
  if (output && hasOutputField) patch.max_output_tokens = Math.min(draft.max_output_tokens || output, output)
  onChange(patch)
 }
 function importConfig(){try{const source=record(JSON.parse(importText)),settings=typeof source.settingsConfig==='string'?record(JSON.parse(source.settingsConfig)):record(source.settingsConfig),data=Object.keys(settings).length?settings:record(source.provider||source),env=record(data.env),auth=record(data.auth)
  let base=first(data.base_url,data.baseUrl,data.api_base,env.OPENAI_BASE_URL,env.ANTHROPIC_BASE_URL);const key=first(data.api_key,data.token,data.apiKey,env.OPENAI_API_KEY,auth.OPENAI_API_KEY,env.ANTHROPIC_API_KEY,env.ANTHROPIC_AUTH_TOKEN)
  if(!base)throw new Error('配置中需要 base_url，或 settingsConfig.env 中的 API Base URL')
  if(env.ANTHROPIC_BASE_URL){base=base.replace(/\/$/,'').replace(/\/messages$/,'');if(!base.endsWith('/v1'))base+='/v1'}
  const format=first(data.api_format)||(env.ANTHROPIC_BASE_URL||env.ANTHROPIC_API_KEY||env.ANTHROPIC_AUTH_TOKEN?'anthropic_messages':base.includes('api.openai.com')?'responses':'chat_completions')
  if(!['responses','chat_completions','anthropic_messages'].includes(format))throw new Error('配置中的 API 协议不支持')
  onChange({base_url:base,api_format:format,auth_mode:first(data.auth_mode)||(env.ANTHROPIC_AUTH_TOKEN&&!env.ANTHROPIC_API_KEY?'bearer':'auto'),model:first(data.model,env.OPENAI_MODEL,env.ANTHROPIC_MODEL)||'',vendor:first(data.vendor)||'custom',...(!editing?{id:first(data.id)||draft.id||'imported-provider'}:{}),name:first(source.name,data.name)||draft.name||'导入的模型服务'})
  onToken(key||'');onClearToken(false);setImportText('');setImporting(false);setNotice('已导入草稿，请核对地址、协议和模型后保存。');setError('')
 }catch(error){setError(error instanceof Error?error.message:'配置 JSON 无效')}}
 const visible=models.filter(model=>(model.id+' '+(model.name||'')).toLowerCase().includes(filter.toLowerCase()))
 const preset=presets.find(preset=>preset.id===draft.vendor)
 const featured=presets.filter(item=>item.featured)
 return <div className="provider-fields">
  {!!featured.length && <label>快速接入模板
   <select value={featured.find(isApplied)?.id || ''} onChange={event => presetChanged(event.target.value)}>
    <option value="" disabled>请选择模板</option>
    {templateGroups.map(group => {
     const items = featured.filter(item => (item.billing_mode || 'usage') === group.id)
     return items.length > 0 && <optgroup key={group.id} label={group.label}>
      {items.map(item => <option key={item.id} value={item.id}>
       {item.short_name || item.name} · {protocolNames[item.api_format] || item.api_format}
      </option>)}
     </optgroup>
    })}
   </select>
  </label>}
  <div className="provider-setup-heading"><span className="field-hint">选择服务商，填写 Key 后获取该接口可见的模型。</span><ActionButton icon="file" onClick={toggleImport}>导入 JSON 配置</ActionButton></div>
  {importing&&<div className="provider-import"><label>模型配置 JSON<textarea aria-label="模型配置 JSON" className="runtime-code" rows={6} value={importText} onChange={e=>setImportText(e.target.value)} placeholder={'{"name":"我的模型","base_url":"https://…/v1","api_format":"chat_completions","api_key":"…","model":"…"}'}/></label><p className="field-hint">支持单个 Provider 对象，以及 OpenAI / Anthropic 环境变量配置（含 settingsConfig.env）。可从上方下拉框选择模板生成 JSON；Key 留空，由你填写。导入内容仅保留在当前表单。</p><ActionButton onClick={importConfig} disabled={!importText.trim()}>读取配置</ActionButton></div>}
  <div className="runtime-two"><label>服务商<select value={draft.vendor||'custom'} onChange={e=>presetChanged(e.target.value)}><option value="custom">自定义兼容服务</option>{presets.filter(preset=>preset.id!=='custom').map(preset=><option key={preset.id} value={preset.id}>{preset.name}</option>)}</select></label><label>API 协议<select value={draft.api_format||'responses'} onChange={e=>changeProtocol(e.target.value)}><option value="responses">OpenAI Responses</option><option value="chat_completions">OpenAI Chat Completions</option><option value="anthropic_messages">Anthropic Messages</option></select></label></div>
  {preset?.note&&<p className="field-hint provider-template-note">{preset.note}{preset.docs_url&&<a href={preset.docs_url} target="_blank" rel="noreferrer">官方接入文档<Icon name="arrow" size={12}/></a>}</p>}
  <label>Base URL<input aria-label="Base URL" type="url" required value={draft.base_url||''} placeholder="https://api.openai.com/v1" onChange={e=>onChange({base_url:e.target.value})}/><span className="field-hint">填写 API 基础地址；可粘贴 responses / chat/completions / messages 地址，保存时自动归一化。</span></label>
  <label>鉴权方式<select value={draft.auth_mode||'auto'} onChange={e=>onChange({auth_mode:e.target.value})}><option value="auto">自动 · 按 API 协议</option><option value="bearer">Authorization · Bearer</option><option value="x-api-key" disabled={(draft.api_format||'responses')==='responses'}>X-API-Key</option></select></label>
  <label>API Key<input type="text" autoComplete="off" spellCheck={false} autoCapitalize="none" autoCorrect="off" value={token} onChange={e=>onToken(e.target.value)} placeholder={draft.credential_configured?'已加密保存；留空保留原凭证':'输入服务商 API Key'}/></label>
  {draft.credential_configured&&<p className="field-hint">API Key 已加密保存，当前显示完整原值，可直接查看和编辑。</p>}
  {draft.credential_configured&&<label className="runtime-check"><input type="checkbox" checked={clearToken} onChange={e=>onClearToken(e.target.checked)}/>清除已保存的凭证</label>}
  <div className="provider-model-actions"><ActionButton icon="refresh" disabled={fetching||testing||clearToken||!draft.base_url||(!token&&!draft.credential_configured)} onClick={()=>void fetchModels()}>{fetching?'正在获取模型…':'一键获取模型列表'}</ActionButton><ActionButton disabled={fetching||testing||clearToken||!draft.base_url||!draft.model||(!token&&!draft.credential_configured)} onClick={()=>void testConnection()}>{testing?'正在测试连接…':'测试模型连接'}</ActionButton><span className="field-hint">获取列表和测试连接均不会保存配置；测试会发送一次最小模型请求。</span></div>
  {connectionNotice&&<p className="field-hint" role="status">{connectionNotice}</p>}
  {error&&<p className="field-error" role="alert">{error}</p>}{notice&&<p className="field-hint" role="status">{notice}</p>}
  {!!models.length&&<div className="provider-model-list"><label>筛选模型<input value={filter} onChange={e=>setFilter(e.target.value)} placeholder="搜索模型名称或 ID"/></label><label>已获取模型<select aria-label="已获取模型" value={visible.some(model=>model.id===draft.model)?draft.model:''} onChange={e=>pickModel(e.target.value)}><option value="">请选择模型 · {visible.length} 项</option>{visible.map(model=><option key={model.id} value={model.id}>{model.id}{model.name&&model.name!==model.id?` · ${model.name}`:''}</option>)}</select></label></div>}
  <label>模型 ID<input required value={draft.model||''} placeholder="从列表选择，或手工填写模型 ID" onChange={e=>onChange({model:e.target.value})}/></label>
  <UIDisclosure title="上下文与输出参数" description="上下文窗口留空时，宿主采用本地默认值">
   <div className="runtime-two">
    <label>上下文窗口 tokens（可选）<input type="number" min={1000} max={limits.window ?? maxContextWindow} value={draft.context_window||''} placeholder="留空使用 BaizAgent 默认" onChange={e=>onChange({context_window:e.target.value?Number(e.target.value):0})}/></label>
    {hasOutputField&&<label>最大输出 tokens（可选）<input type="number" min={1} max={limits.output ?? maxOutputTokens} value={draft.max_output_tokens||''} placeholder="留空由服务端决定（Messages 回退 8192）" onChange={e=>onChange({max_output_tokens:e.target.value?Number(e.target.value):0})}/></label>}
   </div>
   {limits.window&&<p className="field-hint">模型报告的上下文窗口上限为 {limits.window} tokens。</p>}
   {hasOutputField&&limits.output&&<p className="field-hint">模型报告的输出上限为 {limits.output} tokens。</p>}
  </UIDisclosure>
  <p className="field-hint">新运行的初始上下文窗口、输出预留及其来源可在执行历史的“执行信息”中查看。Chat / Messages 通过任务独立的兼容层执行文本和工具调用；能力仍取决于所选模型。</p>
 </div>
}
