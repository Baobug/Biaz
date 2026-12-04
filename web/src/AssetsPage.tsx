import { beijingTime } from './time'
import { useEffect, useState } from 'react'
import { api } from './api'
import { Icon } from './Icon'
import {ActionButton,IntegrationHeading} from './IntegrationUI'
import type { EndpointCatalog, EndpointRecord } from './types'
import './assets.css'
import './traffic.css'

const sourceNames: Record<string, string> = { traffic: '流量', decompile: '反编译', gui: '界面', manual: '人工' }
const stamp = (value: string) => beijingTime(value, 'short')

export default function AssetsPage({ projectId,taskId }: { projectId: string;taskId?:string }) {
  const [data, setData] = useState<EndpointCatalog>({ items: [], summary: { total: 0, tested: 0, untested: 0 } })
  const [query, setQuery] = useState('')
  const [tested, setTested] = useState('')
  const [error, setError] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [offset,setOffset]=useState(0)
  const [loading,setLoading]=useState(true)
  useEffect(() => {
    let active = true
    let timer:ReturnType<typeof setTimeout>|undefined
    setLoading(true)
    async function load() {
      const params = new URLSearchParams({ project_id: projectId })
      if(taskId)params.set('task_id',taskId)
      if (query.trim()) params.set('q', query.trim())
      if (tested) params.set('tested', tested)
      if(offset)params.set('offset',String(offset))
      try {
        const result = await api<EndpointCatalog>(`/api/endpoints?${params}`)
        if (active) {
          if(result.matched!==undefined && offset>0 && offset>=result.matched){setOffset(Math.max(0,Math.floor((result.matched-1)/200)*200));return}
          setData({ ...result,items: result.items || [], summary: result.summary || { total: 0, tested: 0, untested: 0 } }); setError('')
        }
      } catch (reason) { if (active) setError(reason instanceof Error ? reason.message : '无法读取端点资产') }
      finally {if(active){setLoading(false);timer=setTimeout(()=>void load(),4000)}}
    }
    void load()
    return () => { active = false; clearTimeout(timer) }
  }, [projectId,taskId, query, tested, refresh,offset])
  const items=data.items
  const summary = data.summary
  return <>
    <IntegrationHeading eyebrow="ASSETS" title="端点资产" description={taskId?"仅展示本任务归属且在授权范围内的端点；检查结果须有本任务匹配证据。":"按项目汇总 App 触达的服务与 API；查询参数合并到同一端点，原始请求仍保留。"} action={<ActionButton icon="refresh" onClick={()=>setRefresh(value=>value+1)}>刷新</ActionButton>}/>

    {error && <div className="error-banner" role="alert"><Icon name="info" /><div><strong>读取失败</strong><span>{error}</span></div></div>}
    <div className="assets-summary">
      <span><Icon name="globe" size={18} />端点总数<strong>{summary.total}</strong></span>
      <span><Icon name="check" size={18} />已执行检查<strong>{summary.tested}</strong></span>
      <span className="assets-untested"><Icon name="clock" size={18} />待检查<strong>{summary.untested}</strong></span>
      <span className="assets-empty-note">{taskId?'本任务检查单独核对，不继承其他任务的已测状态；已执行检查不代表安全或漏洞成立。':'已执行检查不代表安全或漏洞成立；项目保留历史记录，本任务覆盖须独立核对。'}</span>
    </div>
    <section className="panel traffic-workbench assets-workbench" aria-busy={loading}>
      <div className="traffic-toolbar">
        <div className="search-input"><Icon name="search" size={18} /><input aria-label="搜索端点" placeholder="搜索 host、路径或标题" value={query} onChange={event => {setQuery(event.target.value);setOffset(0)}} /></div>
        <select aria-label="检查状态筛选" value={tested} onChange={event => {setTested(event.target.value);setOffset(0)}}>
          <option value="">全部状态</option>
          <option value="true">已执行检查</option>
          <option value="false">待检查</option>
        </select>
      </div>
      <div className="traffic-table-scroll">
        <table className="traffic-table assets-table" aria-label="端点资产列表">
          <thead><tr>
            <th>方法</th><th>主机</th><th>路径</th><th>来源</th><th>状态</th><th>检查</th><th>关联</th><th>最近出现</th>
          </tr></thead>
          <tbody>
            {items.map(item => <EndpointRow key={item.id} item={item} />)}
          </tbody>
        </table>
        {!items.length && !error && !loading && <div className="traffic-empty"><strong>{query||tested?'没有符合筛选条件的端点':'还没有登记的端点'}</strong><p>{query||tested?'可调整搜索词或检查状态。':'任务流量自动登记；静态发现的接口由 Agent 补充。'}</p></div>}
      </div>
      <div className="assets-pagination">
        <span role="status">{loading?'正在读取…':`符合条件 ${data.matched??items.length} 项${items.length?` · 当前 ${offset+1}–${offset+items.length}`:''}`}</span>
        <div><ActionButton disabled={loading||offset===0} onClick={()=>setOffset(Math.max(0,offset-200))}>上一页</ActionButton><ActionButton disabled={loading||data.next_offset==null} onClick={()=>setOffset(data.next_offset!)}>下一页</ActionButton></div>
      </div>
    </section>
  </>
}

function EndpointRow({ item }: { item: EndpointRecord }) {
  const anchors = item.findings.length + item.features.length
  return <tr>
    <td><span className={`traffic-method method-${item.method.toLowerCase()}`}>{item.method}</span></td>
    <td>{item.host}</td>
    <td title={item.title ? `${item.title} · ${item.path}` : item.path}>{item.title ? <>{item.title}<br /><span className="assets-source">{item.path}</span></> : item.path}</td>
    <td><span className="assets-source">{sourceNames[item.source] || item.source}</span></td>
    <td>{item.status_code ? <span className={`traffic-status ${item.status_code < 400 ? 'success' : item.status_code < 500 ? 'redirect' : 'server-error'}`}>{item.status_code}</span> : <span className="muted">—</span>}</td>
    <td>{item.tested_at ? <span className="assets-tested-badge" title={item.tested_source==='feature_verified'?`匹配真实接口证据 · ${stamp(item.tested_at)}`:`历史检查记录，未补核接口匹配 · ${stamp(item.tested_at)}`}>已执行检查</span> : <span className="assets-untested-badge">待检查</span>}</td>
    <td><span className="assets-anchor" title={`发现 ${item.findings.length} · 功能 ${item.features.length}`}>{anchors ? `${anchors} 项` : '—'}</span></td>
    <td>{stamp(item.last_seen)}</td>
  </tr>
}
