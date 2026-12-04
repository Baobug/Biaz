import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { api } from './api'
import { Icon } from './Icon'
import type { Sample } from './types'
import { ActionButton, IntegrationEmpty, IntegrationError, IntegrationHeading, IntegrationLoading, IntegrationPanel } from './IntegrationUI'

export type StoreItem = { app_id?: string; package: string; name: string; version_name?: string; version_code?: string; icon?: string; detail_url?: string; installs?: string; ref?: string }
export type DownloadJob = { id: string; ref: string; status: 'queued' | 'downloading' | 'completed' | 'failed' | 'cancelled'; sample_id?: string; sample?: Sample; error?: string; bytes_received: number; total_bytes: number; created_at: string; updated_at: string }
const jobNames: Record<DownloadJob['status'], string> = { queued: '等待下载', downloading: '正在下载', completed: '已入样本库', failed: '下载失败', cancelled: '已取消' }
const errorText = (error: unknown) => error instanceof Error ? error.message : '请求失败，请重试'
const bytes = (value: number) => !value ? '0 B' : value < 1024 ? `${value} B` : value < 1024 * 1024 ? `${(value / 1024).toFixed(1)} KiB` : `${(value / 1024 / 1024).toFixed(1)} MiB`
const pending = (job: DownloadJob) => job.status === 'queued' || job.status === 'downloading'
function StoreIcon({ app }: { app: StoreItem }) {
  const [failed, setFailed] = useState(false)
  return <div className="store-app-icon">{app.icon && !failed ? <img src={`/api/appstore/wandoujia/icon?url=${encodeURIComponent(app.icon)}`} alt="" loading="lazy" onError={() => setFailed(true)}/> : <Icon name="box" size={25}/>}</div>
}

export default function StorePage({ onCreateTask, onSamplesChanged, projectId, taskId, readOnly=false }: { onCreateTask: (sampleId: string, sampleName?: string) => void; onSamplesChanged?: () => void; projectId?:string;taskId?:string;readOnly?:boolean }) {
  const context={...(projectId?{project_id:projectId}:{}),...(taskId?{task_id:taskId}:{})};const params=new URLSearchParams(context);const suffix=params.size?`?${params}`:''
  const [mode, setMode] = useState<'search' | 'lookup'>('search')
  const [query, setQuery] = useState('')
  const [results, setResults] = useState<StoreItem[]>([])
  const [searched, setSearched] = useState(false)
  const [searching, setSearching] = useState(false)
  const [searchError, setSearchError] = useState('')
  const [jobs, setJobs] = useState<DownloadJob[]>([])
  const [jobsLoading, setJobsLoading] = useState(true)
  const [jobsError, setJobsError] = useState('')
  const [actionError, setActionError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState('')
  const active = useRef(false)
  const jobsInFlight = useRef(false)
  const completed = useRef(new Set<string>())
  const callbacks = useRef({ onSamplesChanged })
  callbacks.current = { onSamplesChanged }
  const loadJobs = useCallback(async () => {
    if (jobsInFlight.current) return
    jobsInFlight.current = true
    try { const response = await api<{ jobs: DownloadJob[] }>(`/api/appstore/downloads${suffix}`); if (active.current) { setJobs(response.jobs || []); setJobsError('') } }
    catch (error) { if (active.current) setJobsError(errorText(error)) }
    finally { jobsInFlight.current = false; if (active.current) setJobsLoading(false) }
  }, [suffix])
  useEffect(() => { active.current = true; void loadJobs(); return () => { active.current = false } }, [loadJobs])
  const hasPendingJobs = jobs.some(pending)
  useEffect(() => { if (!hasPendingJobs) return; const timer = window.setInterval(() => void loadJobs(), 1800); return () => clearInterval(timer) }, [hasPendingJobs, loadJobs])
  useEffect(() => { let changed = false; for (const job of jobs) if (job.status === 'completed' && !completed.current.has(job.id)) { completed.current.add(job.id); changed = true }; if (changed) callbacks.current.onSamplesChanged?.() }, [jobs])

  function mergeJob(job: DownloadJob) { setJobs(previous => [job, ...previous.filter(item => item.id !== job.id)]) }
  async function search(event: FormEvent) {
    event.preventDefault()
    if (!query.trim()) return
    setSearching(true); setSearchError(''); setSearched(true); setResults([])
    try {
      if (mode === 'search') { const response = await api<{ results: StoreItem[] }>(`/api/appstore/wandoujia/search?q=${encodeURIComponent(query.trim())}`); if (active.current) setResults(response.results || []) }
      else { const response = await api<{ app: StoreItem }>(`/api/appstore/wandoujia/lookup?ref=${encodeURIComponent(query.trim())}`); if (active.current) setResults([{ ...response.app, ref: query.trim() }]) }
    } catch (error) { if (active.current) setSearchError(errorText(error)) }
    finally { if (active.current) setSearching(false) }
  }
  async function download(ref: string) {
    setBusy(`download-${ref}`); setActionError(''); setNotice('')
    try { const response = await api<{ job: DownloadJob }>('/api/appstore/wandoujia/download', { ref, ...context }); if (active.current) { mergeJob(response.job); setNotice('下载已提交，文件校验通过后将自动进入样本库。') } }
    catch (error) { if (active.current) setActionError(errorText(error)) }
    finally { if (active.current) setBusy('') }
  }
  async function cancel(job: DownloadJob) {
    setBusy(`cancel-${job.id}`); setActionError(''); setNotice('')
    try { const response = await api<{ job: DownloadJob }>(`/api/appstore/downloads/${encodeURIComponent(job.id)}/cancel${suffix}`, {}); if (active.current) { mergeJob(response.job); setNotice('下载取消请求已处理。') } }
    catch (error) { if (active.current) setActionError(errorText(error)) }
    finally { if (active.current) setBusy('') }
  }
  async function remove(job: DownloadJob) {
    setBusy(`delete-${job.id}`); setActionError(''); setNotice('')
    try { await api(`/api/appstore/downloads/${encodeURIComponent(job.id)}${suffix}`, {}, 'DELETE'); if (active.current) { setJobs(previous => previous.filter(item => item.id !== job.id)); setNotice(job.status === 'completed' ? '下载记录已删除，样本仍保留在样本库。' : '下载记录已删除。') } }
    catch (error) { if (active.current) setActionError(errorText(error)) }
    finally { if (active.current) setBusy('') }
  }

  return <>
    <IntegrationHeading eyebrow="APP STORE" title="应用商店" description="检索豌豆荚应用、解析包名或详情页，将 APK 校验入库后发起分析。"/>
    <div className="integration-capability"><Icon name="shop" size={20}/><div><strong>应用获取与任务分发</strong><p>搜索应用、解析链接并下载安装包。样本入库后可直接创建审查任务，所有项目共享。</p></div><span className="live-tag">豌豆荚</span></div>
    <IntegrationPanel title="发现应用" subtitle="关键词搜索，或直接解析包名 / 豌豆荚应用页">
      <form className="store-search-form" onSubmit={event => void search(event)}>
        <div className="segmented" aria-label="应用检索方式">
          <button type="button" disabled={searching} className={mode === 'search' ? 'selected' : ''} aria-pressed={mode === 'search'} onClick={() => { setMode('search'); setSearchError(''); setSearched(false); setResults([]) }}>关键词搜索</button>
          <button type="button" disabled={searching} className={mode === 'lookup' ? 'selected' : ''} aria-pressed={mode === 'lookup'} onClick={() => { setMode('lookup'); setSearchError(''); setSearched(false); setResults([]) }}>包名 / 链接解析</button>
        </div>
        <div className="store-search-input">
          <label className="sr-only" htmlFor="store-query">{mode === 'search' ? '应用关键词' : '包名或豌豆荚应用页链接'}</label>
          <div className="search-input store-query-field">
            <Icon name={mode === 'search' ? 'search' : 'link'} size={17}/>
            <input id="store-query" value={query} onChange={event => setQuery(event.target.value)} required maxLength={2048} placeholder={mode === 'search' ? '搜索应用名称或关键词' : '包名或豌豆荚应用链接'}/>
          </div>
          <ActionButton className="primary" icon={searching ? 'clock' : mode === 'search' ? 'search' : 'link'} disabled={searching || !query.trim()} type="submit">{searching ? '请求中…' : mode === 'search' ? '搜索应用' : '解析应用'}</ActionButton>
        </div>
      </form>
      {searchError && <IntegrationError>{searchError}</IntegrationError>}
      {searching ? <IntegrationLoading>正在请求商店，请稍候…</IntegrationLoading> : results.length ? <div className="store-results">{results.map((app, index) => { const ref = app.ref || app.detail_url || app.package || app.app_id || ''; const existing = jobs.find(job => job.ref === ref && pending(job)); return <article className="store-result" key={`${app.app_id || app.package}-${index}`}><StoreIcon app={app}/><div className="store-app-info"><h3>{app.name || app.package || '未命名应用'}</h3><code>{app.package || `应用 ID：${app.app_id || '未知'}`}</code><p>{app.version_name ? `版本 ${app.version_name}` : app.version_code ? `版本号 ${app.version_code}` : '商店未提供版本信息'}{app.installs ? ` · ${app.installs}` : ''}</p></div><ActionButton icon="download" disabled={readOnly || !!busy || !!existing || !ref} onClick={() => void download(ref)}>{existing ? '下载进行中' : busy === `download-${ref}` ? '提交中…' : '下载入库'}</ActionButton></article> })}</div> : !searchError ? <IntegrationEmpty icon={searched ? 'search' : 'shop'} title={searched ? '没有找到匹配的应用' : '从一个应用名称开始'}>{searched ? '尝试更换关键词，或切换为包名 / 链接解析。未返回的应用不会生成虚构条目。' : '提交后才会访问商店。也可以直接粘贴包名或应用详情页链接。'}</IntegrationEmpty> : null}
    </IntegrationPanel>
    {actionError && <IntegrationError>{actionError}</IntegrationError>}
    {notice && <div className="integration-notice" role="status"><Icon name="check" size={17}/>{notice}</div>}
    <IntegrationPanel title="下载与入库" subtitle="后台下载任务按真实进度更新，校验 APK 后统一进入样本库" action={<ActionButton icon="refresh" disabled={jobsLoading} onClick={() => void loadJobs()}>刷新下载</ActionButton>}>
      {jobsError && <IntegrationError retry={() => void loadJobs()}>{jobsError}</IntegrationError>}
      {jobsLoading ? <IntegrationLoading>正在读取本机下载记录…</IntegrationLoading> : jobs.length ? <div className="download-list">{jobs.map(job => { const sampleId = job.sample_id || job.sample?.id; const received = Math.max(0, job.bytes_received || 0); const total = Math.max(0, job.total_bytes || 0); return <article className={`download-row download-${job.status}`} key={job.id}><div className="download-heading"><div className="square-icon teal"><Icon name={job.status === 'completed' ? 'check' : 'download'}/></div><div><h3>{job.sample?.name || job.ref}</h3><span>{jobNames[job.status]}</span></div><div className="download-actions">{pending(job) && <ActionButton icon="close" disabled={readOnly || !!busy} aria-label={`取消下载 ${job.ref}`} onClick={() => void cancel(job)}>取消下载</ActionButton>}{job.status === 'failed' && <ActionButton icon="refresh" disabled={readOnly || !!busy} onClick={() => void download(job.ref)}>重新下载</ActionButton>}{!pending(job) && <ActionButton icon="trash" className="danger" disabled={readOnly || !!busy} aria-label={`删除下载记录 ${job.ref}`} onClick={() => void remove(job)}>{busy === `delete-${job.id}` ? '删除中…' : '删除记录'}</ActionButton>}{job.status === 'completed' && sampleId && <ActionButton className="primary" icon="route" disabled={readOnly} onClick={() => onCreateTask(sampleId, job.sample?.name)}>以此样本创建任务</ActionButton>}</div></div>{pending(job) && <div className="download-progress"><progress max={total || undefined} value={total > 0 ? Math.min(received, total) : undefined} aria-label={`${job.ref} 下载进度`}/><span>{total > 0 ? `${bytes(received)} / ${bytes(total)}` : received > 0 ? `已接收 ${bytes(received)} · 总大小未知` : '等待服务器返回进度 · 总大小未知'}</span></div>}{job.error && <p className="download-error">{job.error}</p>}{job.status === 'completed' && job.sample?.sha256 && <code className="hash-value">SHA256 {job.sample.sha256}</code>}</article> })}</div> : !jobsError ? <IntegrationEmpty icon="download" title="还没有下载记录">在上方选择应用并下载。成功后可直接以样本创建客户端任务，不会自动开始扫描。</IntegrationEmpty> : null}
    </IntegrationPanel>
  </>
}
