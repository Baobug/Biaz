import {useEffect, useState} from 'react'
import {api} from './api'
import {ActionButton, IntegrationError, IntegrationLoading, IntegrationPanel} from './IntegrationUI'
import './download-source.css'

type Mode = 'mirror' | 'official'
type Settings = {mode: Mode; updated_at?: string}
const choices: {mode: Mode; title: string; description: string}[] = [
  {mode:'mirror', title:'国内镜像源', description:'优先使用国内镜像与加速源，缺失或失败时回退官方'},
  {mode:'official', title:'官方源', description:'使用工具与依赖的官方地址，不使用 Baiz 镜像加速'},
]

export default function DownloadSourceSettings() {
  const [saved,setSaved]=useState<Mode>(), [mode,setMode]=useState<Mode>('mirror'), [busy,setBusy]=useState(false), [error,setError]=useState(''), [notice,setNotice]=useState(''), [reload,setReload]=useState(0)
  useEffect(()=>{
    let active=true
    void api<Settings>('/api/settings/download-source').then(value=>{
      if(active){setSaved(value.mode);setMode(value.mode)}
    }).catch(reason=>{if(active)setError(reason instanceof Error?reason.message:'读取下载源失败')})
    return()=>{active=false}
  },[reload])
  async function save(){
    setBusy(true);setError('');setNotice('')
    try{
      const value=await api<Settings>('/api/settings/download-source',{mode},'PUT')
      setSaved(value.mode);setMode(value.mode);setNotice('下载源已保存，后续下载安装将使用此设置。')
    }catch(reason){setError(reason instanceof Error?reason.message:'保存下载源失败')}
    finally{setBusy(false)}
  }
  return <IntegrationPanel title="下载源" subtitle="统一设置工具、运行依赖与 Android 环境的下载来源">
    <div className="download-source-settings">
      {!saved&&!error&&<IntegrationLoading>读取下载源…</IntegrationLoading>}
      <fieldset disabled={!saved||busy} className="download-source-choices"><legend className="sr-only">选择下载源</legend>
        {choices.map(choice=><label key={choice.mode} className={`download-source-choice${mode===choice.mode?' selected':''}`}>
          <input type="radio" name="download-source" aria-label={choice.title} aria-describedby={`download-source-${choice.mode}-help`} value={choice.mode} checked={mode===choice.mode} onChange={()=>{setMode(choice.mode);setNotice('')}}/>
          <span><strong>{choice.title}</strong><small id={`download-source-${choice.mode}-help`}>{choice.description}</small></span>
        </label>)}
      </fieldset>
      <div className="download-source-footer"><p className="field-hint">适用于一键安装、Frida / Python、Android SDK 与系统镜像。版本和校验信息按原有验证规则获取；没有可用镜像的资源保留原下载地址。已安装的工具不重复下载，进行中的安装继续使用开始时的设置。</p>
        <ActionButton className="primary" disabled={!saved||busy||mode===saved} onClick={()=>void save()}>{busy?'保存中…':'保存下载源'}</ActionButton>
      </div>
      {error&&<IntegrationError retry={!saved?()=>{setError('');setReload(value=>value+1)}:undefined}>{error}</IntegrationError>}
      {notice&&<p className="download-source-notice" role="status">{notice}</p>}
    </div>
  </IntegrationPanel>
}
