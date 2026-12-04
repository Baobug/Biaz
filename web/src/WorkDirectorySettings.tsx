import {UIDisclosure} from './UIDisclosure'
import { useEffect, useRef, useState } from 'react'
import { api } from './api'
import { Icon } from './Icon'
import { ActionButton, IntegrationError, IntegrationPanel } from './IntegrationUI'
import './work-directory.css'

export type WorkDirectoryState = { path: string; default_path: string; projects_path: string; samples_path: string; downloads_path: string; updated_at?: string; available: boolean; pending_exports: number; failed_exports: number }

export default function WorkDirectorySettings() {
  const [settings, setSettings] = useState<WorkDirectoryState>(), [path, setPath] = useState(''), [busy, setBusy] = useState(''), [loading, setLoading] = useState(true), [error, setError] = useState(''), [notice, setNotice] = useState('')
  const dirty = useRef(false), active = useRef(true), inFlight = useRef(false)
  useEffect(() => {
    active.current = true
    async function load() {
      if (inFlight.current) return
      inFlight.current = true
      try { const value = await api<WorkDirectoryState>('/api/settings/work-directory'); if (active.current) { setSettings(value); if (!dirty.current) { setPath(value.path || ''); setError('') } } }
      catch (reason) { if (active.current) setError(reason instanceof Error ? reason.message : '读取工作目录失败') }
      finally { inFlight.current = false; if (active.current) setLoading(false) }
    }
    void load(); const timer = window.setInterval(() => void load(), 5000)
    return () => { active.current = false; clearInterval(timer) }
  }, [])
  async function choose() {
    setBusy('choose'); setError(''); setNotice('')
    try { const result = await api<{ path: string; cancelled: boolean }>('/api/settings/work-directory/select', {}); if (active.current && !result.cancelled) { dirty.current = true; setPath(result.path) } }
    catch (reason) { if (active.current) setError(reason instanceof Error ? reason.message : '选择目录失败，可手工输入路径') }
    finally { if (active.current) setBusy('') }
  }
  async function save() {
    setBusy('save'); setError(''); setNotice('')
    try { const value = await api<WorkDirectoryState>('/api/settings/work-directory', { path: path.trim() }, 'PUT'); if (active.current) { dirty.current = false; setSettings(value); setPath(value.path); setNotice('工作目录已保存，新项目与全局样本将使用该目录。') } }
    catch (reason) { if (active.current) setError(reason instanceof Error ? reason.message : '保存工作目录失败') }
    finally { if (active.current) setBusy('') }
  }
  return <IntegrationPanel title="工作目录" subtitle="按项目与任务保存产出，样本统一入库">
    <div className="work-directory-settings">
      <label htmlFor="work-directory-path">工作目录路径</label>
      <div className="work-directory-input"><input id="work-directory-path" value={path} disabled={loading || !!busy} placeholder="输入本机绝对路径，或选择文件夹" onChange={event => { dirty.current = true; setPath(event.target.value); setNotice('') }}/><ActionButton icon="folder" disabled={loading || !!busy} onClick={() => void choose()}>{busy === 'choose' ? '选择中…' : '选择文件夹'}</ActionButton><ActionButton className="primary" disabled={loading || !!busy || !path.trim() || path.trim() === settings?.path} onClick={() => void save()}>{busy === 'save' ? '保存中…' : '保存目录'}</ActionButton></div>
      <p className="field-hint">修改仅影响新建项目和全局样本；已有项目、任务及材料继续使用原目录。执行或下载期间请等待操作结束后修改。</p>
      <UIDisclosure title="目录布局">{settings && <div className="work-directory-layout" aria-label="工作目录布局"><div><Icon name="folder" size={16}/><span>项目 / 任务</span><code>{settings.projects_path}/项目ID/任务ID</code></div><div><Icon name="box" size={16}/><span>全局样本</span><code>{settings.samples_path}</code></div></div>}
      <p className="field-hint">报告、证据、复现脚本、运行输出与流量保留在任务文件夹中。临时文件同样保留，任务结束、取消或服务重启均不会触发自动删除。</p></UIDisclosure>
      {settings && !settings.available && <IntegrationError>当前工作目录不可用。请恢复原目录，或选择新的目录供后续工作使用。</IntegrationError>}
      {!!settings?.pending_exports && <div className="runtime-notice" role="status">{settings.pending_exports} 个任务的产出等待同步{settings.failed_exports ? `，其中 ${settings.failed_exports} 个目录暂时不可写` : ''}。原目录恢复后会自动重试。</div>}
      {error && <IntegrationError>{error}</IntegrationError>}{notice && <p className="work-directory-notice" role="status"><Icon name="check" size={15}/>{notice}</p>}
    </div>
  </IntegrationPanel>
}
