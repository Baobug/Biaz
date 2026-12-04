import {UIDisclosure} from './UIDisclosure'
import {useEffect,useState,type FormEvent} from 'react'
import {api} from './api'
import {ActionButton as Button,IntegrationError} from './IntegrationUI'

type Limits={agent_concurrency:number;tool_concurrency:number;light_tool_concurrency:number;tool_memory_mib:number}
const defaults:Limits={agent_concurrency:3,tool_concurrency:2,light_tool_concurrency:3,tool_memory_mib:6144}
function normalize(value:Limits):Limits{return {...value,light_tool_concurrency:value.light_tool_concurrency??defaults.light_tool_concurrency,tool_memory_mib:value.tool_memory_mib??defaults.tool_memory_mib}}
function valid(value:Limits){return Number.isInteger(value?.agent_concurrency)&&value.agent_concurrency>=1&&value.agent_concurrency<=16&&Number.isInteger(value?.tool_concurrency)&&value.tool_concurrency>=1&&value.tool_concurrency<=8&&Number.isInteger(value.light_tool_concurrency)&&value.light_tool_concurrency>=1&&value.light_tool_concurrency<=4&&Number.isInteger(value.tool_memory_mib)&&value.tool_memory_mib>=4096&&value.tool_memory_mib<=65536}

export default function RuntimeLimitsSettings(){
 const [draft,setDraft]=useState<Limits>(defaults),[ready,setReady]=useState(false),[loading,setLoading]=useState(true),[busy,setBusy]=useState(false),[error,setError]=useState(''),[notice,setNotice]=useState('')
 async function load(){setLoading(true);setReady(false);setError('');try{const value=normalize(await api<Limits>('/api/runtime/limits'));if(!valid(value))throw new Error('并发配置响应无效');setDraft(value);setReady(true);setNotice('')}catch{setNotice('未能读取并发配置，请重新读取后保存。')}finally{setLoading(false)}}
 useEffect(()=>{void load()},[])
 async function save(event:FormEvent){event.preventDefault();setError('');setNotice('');if(!valid(draft)){setError('请输入范围内的整数');return}setBusy(true);try{const value=normalize(await api<Limits>('/api/runtime/limits',draft,'PUT'));if(!valid(value))throw new Error('保存响应无效，请重新读取并发配置');setDraft(value);setNotice('并发配置已保存。Agent 在下一次启动或恢复执行时生效，工具队列按新上限调度。')}catch(error){setError((error as Error).message)}finally{setBusy(false)}}
 return <UIDisclosure title="并发与资源调度" description="调整 Agent、工具并发与内存预算" meta={loading?'读取中…':ready?`${draft.agent_concurrency} Agent · ${draft.tool_concurrency} 重型 · ${draft.light_tool_concurrency} 轻量`:'待配置'} attention={!!error||!loading&&!ready}>
  <div className="ui-section-toolbar"><p className="field-hint">保存在当前工作空间，新启动或恢复任务时生效。</p><Button disabled={loading||busy} icon="refresh" onClick={()=>void load()}>重新读取并发配置</Button></div>
  <form className="runtime-form" aria-label="并发与资源调度" onSubmit={event=>void save(event)}>
   <div className="runtime-two">
    <label>Agent 并发上限<input type="number" min={1} max={16} step={1} required value={Number.isFinite(draft.agent_concurrency)?draft.agent_concurrency:''} disabled={!ready||busy} onChange={event=>setDraft({...draft,agent_concurrency:event.target.valueAsNumber})}/><span className="field-hint">1–16；限制每次执行的 Agent 并发，新启动或恢复时生效。</span></label>
    <label>逆向工具并发上限<input type="number" min={1} max={8} step={1} required value={Number.isFinite(draft.tool_concurrency)?draft.tool_concurrency:''} disabled={!ready||busy} onChange={event=>setDraft({...draft,tool_concurrency:event.target.valueAsNumber})}/><span className="field-hint">1–8；限制 JADX、apktool、DEX 反汇编等重型作业，仍受内存预算约束。</span></label>
    <label>轻量工具并发上限<input type="number" min={1} max={4} step={1} required value={draft.light_tool_concurrency} disabled={!ready||busy} onChange={event=>setDraft({...draft,light_tool_concurrency:event.target.valueAsNumber})}/><span className="field-hint">1–4；Manifest、签名、类索引和 native 字符串独立排队。</span></label>
    <label>工具内存预算（MiB）<input type="number" min={4096} max={65536} step={1} required value={draft.tool_memory_mib} disabled={!ready||busy} onChange={event=>setDraft({...draft,tool_memory_mib:event.target.valueAsNumber})}/><span className="field-hint">4096–65536；默认6144，同时运行的作业先预留预算再启动。</span></label>
   </div>
   <p className="field-hint">重型作业每个预留 4 GiB，轻量 Java 作业512 MiB，内置类索引64 MiB。预算限制作业准入，JVM 堆以外还有额外开销；降低上限会等待已有作业完成。</p>
   {error&&<IntegrationError>{error}</IntegrationError>}{notice&&<p role="status" className="field-hint">{notice}</p>}
   <div><Button type="submit" disabled={!ready||busy||loading}>{busy?'保存中…':'保存并发配置'}</Button></div>
  </form>
 </UIDisclosure>
}
