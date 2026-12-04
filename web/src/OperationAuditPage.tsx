import {UIDisclosure} from './UIDisclosure'
import { useEffect, useMemo, useRef, useState } from 'react'
import { api } from './api'
import { Icon } from './Icon'
import { ActionButton, IntegrationEmpty, IntegrationError, IntegrationHeading } from './IntegrationUI'
import type { Project } from './types'
import './operation-audit.css'

export type OperationAudit = {
  id: string; time: string; finished_at?: string; actor: string; source: string; action: string; summary: string; status: string
  project_id?: string; project_name?: string; task_id?: string; task_name?: string; run_id?: string; queue_id?: string; module?: string
  method?: string; path?: string; status_code?: number; duration_ms: number; details: Record<string, unknown>
}
type Option = { id: string; name: string; project_id?: string }
export type OperationAuditState = { entries: OperationAudit[]; total: number; users: number; ai: number; failures: number; limit: number; offset: number; projects: Option[]; tasks: Option[] }
const empty: OperationAuditState = { entries: [], total: 0, users: 0, ai: 0, failures: 0, limit: 50, offset: 0, projects: [], tasks: [] }
const actors: Record<string, string> = { user: '用户操作', ai: 'AI 操作', system: '系统事件' }
const sources: Record<string, string> = { http: '接口请求', web: '页面操作', native: 'BaizAgent', task: '任务事件', system: '系统状态' }
const statuses: Record<string, string> = { success: '成功', failure: '失败', running: '执行中', interrupted: '已中断', info: '记录', unknown: '结果未知' }
const modules: Record<string, string> = { backend: '服务端', reverse: '客户端', both: '双方向', validation: '动态验证' }
const dateOptions = { timeZone: 'Asia/Shanghai', hour12: false } as const
function stamp(value: string, full = true) {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value || '—'
  return new Intl.DateTimeFormat('zh-CN', { ...dateOptions, ...(full ? { year: 'numeric', month: '2-digit', day: '2-digit' } as const : {}), hour: '2-digit', minute: '2-digit', second: '2-digit', ...(full ? { fractionalSecondDigits: 3 } as const : {}) }).format(date)
}
function day(value: string) { const date = new Date(value); return Number.isNaN(date.getTime()) ? '' : new Intl.DateTimeFormat('zh-CN', { ...dateOptions, year: 'numeric', month: '2-digit', day: '2-digit' }).format(date) }
const pretty = (value: unknown) => typeof value === 'string' ? value : JSON.stringify(value, null, 2)

export default function OperationAuditPage({ projects, onOpenTask, initialProject = '' }: { initialProject?: string; projects: Project[]; onOpenTask: (projectId: string, taskId: string) => void }) {
  const [data, setData] = useState<OperationAuditState>(empty), [loading, setLoading] = useState(true), [error, setError] = useState('')
  const [query, setQuery] = useState(''), [search, setSearch] = useState(''), [actor, setActor] = useState(''), [status, setStatus] = useState('')
  const [project, setProject] = useState(initialProject), [task, setTask] = useState(''), [from, setFrom] = useState(''), [until, setUntil] = useState('')
  const [offset, setOffset] = useState(0), [limit, setLimit] = useState(50), [refresh, setRefresh] = useState(0), [expanded, setExpanded] = useState('')
  const [synced, setSynced] = useState(''), [filtersOpen, setFiltersOpen] = useState(false)
  const expandedRef = useRef(expanded); expandedRef.current = expanded
  const previousURL = useRef('')
  useEffect(() => { if (query.trim() === search) return; const timer = window.setTimeout(() => { setSearch(query.trim()); setOffset(0) }, 300); return () => clearTimeout(timer) }, [query])
  const invalidRange = !!(from && until && from > until)
  const url = useMemo(() => {
    const values = new URLSearchParams({ limit: String(limit), offset: String(offset) })
    for (const [key, value] of Object.entries({ actor, status, project_id: project, task_id: task, q: search })) if (value) values.set(key, value)
    for (const [key, value] of [['from', from], ['until', until]]) if (value) values.set(key, new Date(`${value}+08:00`).toISOString())
    return `/api/audit/logs?${values}`
  }, [actor, status, project, task, search, from, until, limit, offset])
  useEffect(() => {
    if (invalidRange) { setLoading(false); return }
    let active = true, inFlight = false
    if (previousURL.current !== url) { setData(empty); setExpanded(''); previousURL.current = url }
    setLoading(true); setError('')
    async function load() {
      if (inFlight) return
      inFlight = true
      try {
        const value = await api<OperationAuditState>(url)
        if (active) { setData({ ...empty, ...value, entries: value.entries || [], projects: value.projects || [], tasks: value.tasks || [] }); setError(''); setSynced(new Date().toISOString()) }
      } catch (reason) { if (active) setError(reason instanceof Error ? reason.message : '日志暂不可用') }
      finally { inFlight = false; if (active) setLoading(false) }
    }
    void load()
    const timer = window.setInterval(() => { if (!expandedRef.current && offset === 0) void load() }, 5000)
    return () => { active = false; clearInterval(timer) }
  }, [url, refresh, invalidRange, offset])
  const projectOptions = [...new Map([...data.projects, ...projects].map(item => [item.id, item])).values()]
  const taskOptions = data.tasks.filter(item => !project || item.project_id === project)
  const filterCount = [status, project, task, from, until].filter(Boolean).length
  const filtersActive = !!(query || actor || status || project || task || from || until)
  function reset() { setQuery(''); setSearch(''); setActor(''); setStatus(''); setProject(''); setTask(''); setFrom(''); setUntil(''); setOffset(0) }

  return <>
    <IntegrationHeading eyebrow="OPERATION LOG" title="日志审计" description="按时间追溯用户操作、AI 执行与系统事件，展开查看操作参数、结果及关联记录。" action={<div className="export-actions">{!invalidRange && <a className="button" href={`${url}&export=jsonl`} download target="_blank" rel="noreferrer" title="包含筛选范围内所有页的日志，可能含敏感信息，请妥善保存">{project ? '导出所选项目日志' : '导出日志（全部项目）'}</a>}<ActionButton icon="refresh" disabled={loading || invalidRange} onClick={() => setRefresh(value => value + 1)}>刷新日志</ActionButton></div>}/>
    <div className="operation-audit-stats" aria-label="当前筛选日志统计">
      {[['全部记录', data.total], ['用户操作', data.users], ['AI 操作', data.ai], ['失败与中断', data.failures]].map(([label, count]) => <div key={label}><span>{label}</span><strong>{Number(count).toLocaleString()}</strong></div>)}
    </div>
    <section className="panel operation-audit-panel" aria-busy={loading}>
      <div className="operation-audit-toolbar">
        <div className="operation-audit-search-row"><div className="search-input"><Icon name="search" size={16}/><input aria-label="搜索操作日志" placeholder="搜索操作、命令、项目、任务或记录 ID" value={query} onChange={event => setQuery(event.target.value)}/></div><div className="operation-audit-actor-controls"><div className="segmented" aria-label="操作执行者">{[['', '全部'], ['user', '用户'], ['ai', 'AI'], ['system', '系统']].map(([value, label]) => <button type="button" key={value} aria-pressed={actor === value} className={actor === value ? 'selected' : ''} onClick={() => { setActor(value); setOffset(0) }}>{label}</button>)}</div><ActionButton className="operation-audit-filter-toggle" icon="settings" aria-expanded={filtersOpen} aria-controls="operation-audit-filters" onClick={() => setFiltersOpen(value => !value)}>筛选{filterCount ? ` · ${filterCount}` : ''}</ActionButton></div></div>
        <div id="operation-audit-filters" className={`operation-audit-filters ${filtersOpen ? 'filters-open' : ''}`}>
          <label>操作结果<select aria-label="日志操作结果" value={status} onChange={event => { setStatus(event.target.value); setOffset(0) }}><option value="">全部结果</option>{Object.entries(statuses).map(([value, label]) => <option key={value} value={value}>{label}</option>)}</select></label>
          <label>项目<select aria-label="日志项目" value={project} onChange={event => { setProject(event.target.value); setTask(''); setOffset(0) }}><option value="">全部项目</option>{projectOptions.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label>
          <label>任务<select aria-label="日志任务" value={task} onChange={event => { setTask(event.target.value); setOffset(0) }}><option value="">全部任务</option>{taskOptions.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label>
          <label>开始时间<input type="datetime-local" aria-label="日志开始时间（北京时间）" value={from} onChange={event => { setFrom(event.target.value); setOffset(0) }}/></label>
          <label>结束时间<input type="datetime-local" aria-label="日志结束时间（北京时间）" value={until} onChange={event => { setUntil(event.target.value); setOffset(0) }}/></label>
          {filtersActive && <button className="inline-link operation-audit-reset" onClick={reset}>重置筛选</button>}
        </div>
      </div>
      {(error || invalidRange) && <IntegrationError>{invalidRange ? '开始时间不能晚于结束时间。' : error}</IntegrationError>}
      <div className="operation-audit-table-heading" aria-hidden="true"><span>时间 / 北京时间</span><span>执行者</span><span>操作</span><span>项目 / 任务</span><span>结果 / 耗时</span><span/></div>
      {loading && !data.entries.length ? <div className="integration-loading" role="status"><span className="loader small-loader"/>正在读取操作日志…</div> : data.entries.length ? <ol className="operation-audit-records">{data.entries.map(entry => {
        const open = expanded === entry.id
        return <li key={entry.id} className={open ? 'operation-audit-record expanded' : 'operation-audit-record'}>
          <button type="button" className="operation-audit-row" aria-expanded={open} aria-controls={`audit-detail-${entry.id}`} aria-label={`${open ? '收起' : '查看'}日志：${entry.summary}`} onClick={() => setExpanded(open ? '' : entry.id)}>
            <span className="operation-audit-time"><time dateTime={entry.time}>{stamp(entry.time, false)}</time><small>{day(entry.time)}</small></span>
            <span className={`operation-audit-actor actor-${entry.actor}`}><Icon name={entry.actor === 'ai' ? 'code' : entry.actor === 'user' ? 'user' : 'settings'} size={14}/>{actors[entry.actor] || entry.actor}</span>
            <span className="operation-audit-operation"><strong title={entry.summary}>{entry.summary}</strong><small>{sources[entry.source] || entry.source}{entry.module ? ` · ${modules[entry.module] || entry.module}` : ''}{entry.details?.historical === true ? ' · 历史补录' : ''}{entry.details?.task_mode === 'simulation' ? ' · 模拟任务' : ''}</small></span>
            <span className="operation-audit-context"><strong title={entry.project_name || entry.project_id}>{entry.project_name || (entry.project_id ? entry.project_id : '全局工作空间')}</strong><small title={entry.task_name || entry.task_id}>{entry.task_name || entry.task_id || '—'}</small></span>
            <span className="operation-audit-result"><span className={`audit-status status-${entry.status}`}>{entry.status === 'success' && ['queued', 'running', 'downloading', 'requested'].includes(String(entry.details?.response_status)) ? '已受理' : statuses[entry.status] || entry.status}</span><small>{entry.status === 'running' ? '进行中' : ['task', 'system', 'web'].includes(entry.source) || entry.details?.start_time_unknown === true ? '—' : `${entry.duration_ms} ms`}</small></span>
            <Icon name="chevron" size={15} className="operation-audit-chevron"/>
          </button>
          {open && <div id={`audit-detail-${entry.id}`} className="operation-audit-detail">
            <p className="operation-audit-detail-summary">{typeof entry.details?.message === 'string' ? entry.details.message : entry.summary}</p>
            <dl className="operation-audit-metadata">
              {[['记录 ID', entry.id], ['开始时间', stamp(entry.time)], ['结束时间', entry.finished_at ? stamp(entry.finished_at) : '尚未结束'], ['操作类型', entry.action], ['请求方式', entry.method], ['接口路径', entry.path], ['HTTP 状态', entry.status_code], ['运行 ID', entry.run_id], ['队列 ID', entry.queue_id], ['项目 ID', entry.project_id], ['任务 ID', entry.task_id]].filter(([, value]) => !!value).map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}
            </dl>
            {typeof entry.details?.command === 'string' && entry.details.command && <section className="operation-audit-code"><h3>执行命令</h3><pre>{entry.details.command}</pre></section>}
            {typeof entry.details?.output === 'string' && entry.details.output && <UIDisclosure title="命令输出"><section className="operation-audit-code"><pre>{entry.details.output}</pre></section></UIDisclosure>}
            <UIDisclosure title="操作详情"><section className="operation-audit-code"><pre>{pretty(Object.fromEntries(Object.entries(entry.details || {}).filter(([key]) => key !== 'command' && key !== 'output' && key !== 'message')))}</pre></section></UIDisclosure>
            {entry.task_id && entry.project_id && <ActionButton icon="arrow" onClick={() => onOpenTask(entry.project_id!, entry.task_id!)}>查看关联任务</ActionButton>}
          </div>}
        </li>
      })}</ol> : !error && !invalidRange ? <IntegrationEmpty icon="file" title={filtersActive ? '没有符合条件的操作日志' : '还没有操作记录'}>{filtersActive ? '调整执行者、时间或关键词后重试。' : '页面操作、任务执行、工具调用和系统状态变化会记录在这里。'}</IntegrationEmpty> : null}
      <footer className="operation-audit-footer"><span>{data.total ? `${offset + 1}–${Math.min(offset + data.entries.length, data.total)} / ${data.total} 条` : '0 条记录'}<small>{expanded ? '查看详情时暂停自动同步' : offset ? '历史分页 · 手动刷新' : synced ? `同步于 ${stamp(synced, false)}` : '每 5 秒自动同步'}</small></span><div><label className="sr-only" htmlFor="audit-page-size">每页日志数</label><select id="audit-page-size" value={limit} onChange={event => { setLimit(Number(event.target.value)); setOffset(0) }}>{[25,50,100].map(size => <option key={size} value={size}>{size} 条 / 页</option>)}</select><ActionButton disabled={offset === 0 || loading} onClick={() => setOffset(Math.max(0, offset - limit))}>上一页</ActionButton><ActionButton disabled={offset + limit >= data.total || loading} onClick={() => setOffset(offset + limit)}>下一页</ActionButton></div></footer>
    </section>
  </>
}
