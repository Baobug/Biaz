import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { api } from './api'
import { Icon } from './Icon'
import type { Project } from './types'

export type GuardAuditEntry = {
  time: string
  project_id: string
  project_name: string
  task_id: string
  task_name: string
  queue_id: string
  run_id: string
  module: string
  kind: string
  command?: string
  cwd?: string
  allowed: boolean
  category?: string
  rule?: string
  reason?: string
  reviewed: boolean
  judge_reason?: string
  command_sha256?:string
  command_bytes?:number
  command_truncated?:boolean
  review_count?:number
  scripts?:{path:string;sha256:string;bytes:number;allowed:boolean;reviewed:boolean;rule:string;reason?:string;judge_reason?:string}[]
}

export type GuardAuditState = {
  entries: GuardAuditEntry[]
  total: number
  requests: number
  blocked: number
  reviewed: number
  limit: number
  offset: number
}

const emptyAudit: GuardAuditState = { entries: [], total: 0, requests: 0, blocked: 0, reviewed: 0, limit: 200, offset: 0 }
const categoryNames: Record<string, string> = {
  delete_method: 'DELETE 请求方法', destructive_file: '删除或破坏文件', destructive_sql: '破坏性 SQL',
  mass_fuzz: '批量扫描、Fuzz 或压测', bulk_transfer: '批量导出或转储', destructive_process: '停止服务或删除容器',
  obfuscated_exec: '编码混淆后执行', delete_endpoint: '删除类接口', automated_scanner: '自动化扫描器',
  script_review: '脚本内容审计', file_change: '工作区外文件修改', permissions: '权限提升', unknown: '未知审批类型',
  command: '命令执行审批', legacy_command: '命令执行审批', legacy_patch: '文件修改审批',
}
const moduleNames: Record<string, string> = { backend: '服务端', reverse: '客户端', both: '双方向' }
const stamp = (value: string) => {
  if (!value) return '—'
  const parsed = new Date(value)
  if (Number.isNaN(parsed.getTime())) return value
  return new Intl.DateTimeFormat('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', timeZone: 'Asia/Shanghai', hour12: false }).format(parsed)
}
const categoryName = (entry: GuardAuditEntry) => categoryNames[entry.category || ''] || entry.category || categoryNames[entry.kind] || entry.kind || '审批请求'

function Heading({ action }: { action: ReactNode }) {
  return <div className="page-heading"><div><div className="eyebrow">GUARD AUDIT</div><h1>护栏审计</h1><p>查看 BaizAgent 执行过程中被拦截、AI 复核或放行的命令与审批请求。</p></div><div className="page-actions">{action}</div></div>
}
function Section({ title, subtitle, children }: { title: string; subtitle: string; children: ReactNode }) {
  return <section className="panel"><div className="panel-heading"><div><h2>{title}</h2><p>{subtitle}</p></div></div>{children}</section>
}

export default function GuardPage({ projects, onOpenTask }: { projects: Project[]; onOpenTask: (projectId: string, taskId: string) => void }) {
  const [projectId, setProjectId] = useState('')
  const [result, setResult] = useState('all')
  const [data, setData] = useState<GuardAuditState>(emptyAudit)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const alive = useRef(false)
  const inFlight = useRef('')
  const filterKey = `${projectId}/${result}`
  const activeKey = useRef(filterKey)
  activeKey.current = filterKey
  const load = useCallback(async (manual = false) => {
    const key = filterKey
    if (inFlight.current === key) return
    inFlight.current = key
    if (manual) setRefreshing(true)
    const params = new URLSearchParams({ limit: '200' })
    if (projectId) params.set('project_id', projectId)
    if (result !== 'all') params.set('result', result)
    try {
      const value = await api<GuardAuditState>(`/api/guard/audit?${params}`)
      if (!alive.current || activeKey.current !== key) return
      setData({ ...emptyAudit, ...value, entries: Array.isArray(value?.entries) ? value.entries : [] })
      setError('')
    } catch (reason) {
      if (alive.current && activeKey.current === key) setError(reason instanceof Error ? reason.message : '无法读取护栏审计')
    } finally {
      if (inFlight.current === key) inFlight.current = ''
      if (alive.current && activeKey.current === key) { setLoading(false); setRefreshing(false) }
    }
  }, [filterKey, projectId, result])
  useEffect(() => {
    alive.current = true
    setLoading(true)
    setData(emptyAudit)
    setError('')
    void load()
    const timer = window.setInterval(() => void load(), 2500)
    return () => { alive.current = false; window.clearInterval(timer) }
  }, [load])

  return <>
    <Heading action={<button className="button" disabled={refreshing} onClick={() => void load(true)}><Icon name="refresh" size={17}/> 刷新记录</button>}/>
    <div className="integration-capability"><Icon name="shield"/><div><strong>护栏只在 BaizAgent 执行模式下产生审批记录</strong><p>模拟执行不会触发审批。记录的是升级到平台的命令、文件修改与权限请求，凭证和令牌按原值保留。审计明细另存于宿主 work/guard 目录，页面只读。</p></div><span className="type-tag">只读</span></div>

    <div className="stats-grid">
      <article className="stat-card"><div className="stat-top"><span>审批与拦截请求</span><span className="stat-icon amber"><Icon name="shield" size={17}/></span></div><strong className="stat-number">{String(data.requests).padStart(2, '0')}</strong><p>当前筛选范围的全部记录</p></article>
      <article className="stat-card"><div className="stat-top"><span>已拦截</span><span className="stat-icon teal"><Icon name="close" size={17}/></span></div><strong className="stat-number">{String(data.blocked).padStart(2, '0')}</strong><p>硬规则或 AI 复核后拒绝</p></article>
      <article className="stat-card"><div className="stat-top"><span>AI 复核</span><span className="stat-icon blue"><Icon name="route" size={17}/></span></div><strong className="stat-number">{String(data.reviewed).padStart(2, '0')}</strong><p>删除类接口与定向扫描器</p></article>
      <article className="stat-card"><div className="stat-top"><span>当前显示</span><span className="stat-icon violet"><Icon name="activity" size={17}/></span></div><strong className="stat-number">{String(data.entries.length).padStart(2, '0')}</strong><p>{data.total} 条匹配记录中的最新条目</p></article>
    </div>

    {error && <div className="error-banner" role="alert"><Icon name="info"/><div><strong>无法读取护栏审计</strong><span>{error}。审计文件保留在宿主数据目录，可稍后重试。</span></div><button className="button" onClick={() => void load(true)}>重试</button></div>}

    <Section title="审批与拦截记录" subtitle={`${data.total} 条匹配记录 · 每 2.5 秒同步`}>
      <div className="guard-toolbar">
        <label className="guard-project-filter">项目
          <select aria-label="按项目筛选" value={projectId} onChange={event => setProjectId(event.target.value)}>
            <option value="">全部项目</option>
            {projects.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}
          </select>
        </label>
        <div className="segmented" aria-label="结果筛选">
          {[['all', '全部'], ['blocked', '拦截'], ['reviewed', 'AI 复核']].map(([value, label]) => <button key={value} aria-pressed={result === value} className={result === value ? 'selected' : ''} onClick={() => setResult(value)}>{label}</button>)}
        </div>
      </div>
      {loading && !data.entries.length ? <div className="integration-loading"><span className="loader small-loader"/>正在读取审计日志…</div> : data.entries.length ? <div className="guard-list">{data.entries.map((entry, index) => <article className="guard-entry" key={`${entry.task_id}/${entry.queue_id}/${entry.time}/${index}`}>
        <div className="guard-entry-head">
          <span className={`square-icon ${entry.allowed ? 'teal' : 'amber'}`}><Icon name="shield" size={18}/></span>
          <div className="guard-entry-title"><h3>{categoryName(entry)}</h3><span>{entry.project_name || '未关联项目'} · {entry.task_name || '未知任务'}</span></div>
          <div className="guard-entry-badges">
            <span className={`badge ${entry.allowed ? 'success' : 'danger'}`}><span className="badge-dot"/>{entry.allowed ? '放行' : '已拦截'}</span>
            {entry.reviewed && <span className="badge warning"><span className="badge-dot"/>AI 复核</span>}
          </div>
        </div>
        <div className="guard-entry-meta"><time>{stamp(entry.time)}</time><span>{moduleNames[entry.module] || entry.module || '未知方向'}</span>{entry.rule && <code className="type-tag">{entry.rule}</code>}</div>
        {entry.command && <pre className="guard-command">{entry.command}</pre>}
        {entry.reason && <p className="guard-reason">平台判定：{entry.reason}</p>}
        {entry.judge_reason && <p className="guard-reason">复核意见：{entry.judge_reason}</p>}
        {(entry.command_sha256||entry.scripts?.length)&&<details className="guard-reason"><summary>审查覆盖与文件指纹{entry.review_count?` · ${entry.review_count} 次 AI 复核`:''}</summary>{entry.command_sha256&&<p>命令 SHA-256：<code>{entry.command_sha256}</code>{entry.command_truncated?' · 页面仅显示命令摘要':''}</p>}{entry.scripts?.map(script=><div key={script.path}><strong>{script.path}</strong><p>{script.allowed?'允许':'拦截'} · {script.reviewed?'已请求 AI 复核':'规则判定'} · {script.bytes} bytes</p><code>{script.sha256}</code>{script.judge_reason&&<p>{script.judge_reason}</p>}</div>)}</details>}

        <div className="guard-entry-footer"><button className="inline-link" onClick={() => onOpenTask(entry.project_id, entry.task_id)}><Icon name="link" size={14}/>查看任务</button><span className="tiny muted">队列 {entry.queue_id}{entry.run_id ? ` · 运行 ${entry.run_id}` : ''}</span></div>
      </article>)}</div> : <div className="empty"><div className="empty-icon"><Icon name="shield" size={27}/></div><h3>{data.requests ? '当前筛选没有匹配记录' : '还没有护栏审批记录'}</h3><p>{data.requests ? '切换项目或结果筛选查看其他记录。' : '使用 BaizAgent 模式运行任务后，升级到平台的命令、文件修改和权限请求会记录在这里；模拟执行不会产生记录。'}</p></div>}
    </Section>
  </>
}
