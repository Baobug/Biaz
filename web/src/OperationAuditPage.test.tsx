import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import OperationAuditPage, { type OperationAuditState } from './OperationAuditPage'

const project = { id: 'p', name: '审查项目', description: '', scope: [], created_at: '' }
const data: OperationAuditState = { entries: [{ id: 'log-1', time: '2026-10-22T00:00:00.123Z', finished_at: '2026-10-22T00:00:01.123Z', actor: 'ai', source: 'native', action: 'command', summary: '执行命令', status: 'failure', project_id: 'p', project_name: '审查项目', task_id: 't', task_name: '接口审查', run_id: 'run-1', duration_ms: 1000, details: { command: 'jadx --version', output: 'synthetic CLI failure', exit_code: 1 } }], total: 101, users: 20, ai: 80, failures: 1, limit: 50, offset: 0, projects: [{ id: 'p', name: '审查项目' }], tasks: [{ id: 't', name: '接口审查', project_id: 'p' }] }
const response = (body: unknown, status = 200) => ({ ok: status < 400, status, json: async () => body }) as Response

describe('operation audit', () => {
  it('exports the selected project and current filters', async () => {
    vi.stubGlobal('fetch',vi.fn(async()=>response(data)))
    render(<OperationAuditPage projects={[project]} initialProject="p" onOpenTask={vi.fn()}/>)
    await screen.findByRole('button',{name:'查看日志：执行命令'})
    fireEvent.click(within(screen.getByLabelText('操作执行者')).getByRole('button',{name:'AI'}))
    const params=new URL((screen.getByRole('link',{name:'导出所选项目日志'}) as HTMLAnchorElement).href).searchParams
    expect(params.get('project_id')).toBe('p');expect(params.get('actor')).toBe('ai');expect(params.get('export')).toBe('jsonl')
  })
  it('expands exact command, output and timestamps and opens the linked task', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => response(data)))
    const open = vi.fn(); render(<OperationAuditPage projects={[project]} onOpenTask={open}/>)
    fireEvent.click(await screen.findByRole('button', { name: '查看日志：执行命令' }))
    expect(screen.getByText('jadx --version')).toBeInTheDocument()
    expect(screen.getByText('synthetic CLI failure')).toBeInTheDocument()
    expect(screen.getByText('2026/10/22 08:00:00.123')).toBeInTheDocument()
    expect(screen.getByText('查看详情时暂停自动同步')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '查看关联任务' }))
    expect(open).toHaveBeenCalledWith('p', 't')
  })

  it('persists pagination and resets it when a filter changes', async () => {
    const fetcher = vi.fn(async (_url: string) => response(data)); vi.stubGlobal('fetch', fetcher)
    render(<OperationAuditPage projects={[project]} onOpenTask={vi.fn()}/>)
    await screen.findByRole('button', { name: '查看日志：执行命令' })
    fireEvent.click(screen.getByRole('button', { name: '下一页' }))
    await waitFor(() => expect(fetcher).toHaveBeenCalledWith('/api/audit/logs?limit=50&offset=50', expect.anything()))
    fireEvent.click(within(screen.getByLabelText('操作执行者')).getByRole('button', { name: 'AI' }))
    await waitFor(() => expect(fetcher).toHaveBeenCalledWith('/api/audit/logs?limit=50&offset=0&actor=ai', expect.anything()))
  })

  it('uses Beijing time for the query and rejects an inverted range', async () => {
    const fetcher = vi.fn(async (_url: string) => response(data)); vi.stubGlobal('fetch', fetcher)
    render(<OperationAuditPage projects={[project]} onOpenTask={vi.fn()}/>)
    await screen.findByRole('button', { name: '查看日志：执行命令' })
    fireEvent.change(screen.getByLabelText('日志开始时间（北京时间）'), { target: { value: '2026-10-22T08:00' } })
    await waitFor(() => expect(fetcher.mock.calls.some(([url]) => String(url).includes('from=2026-10-22T00%3A00%3A00.000Z'))).toBe(true))
    fireEvent.change(screen.getByLabelText('日志结束时间（北京时间）'), { target: { value: '2026-10-21T08:00' } })
    expect(screen.getByRole('alert')).toHaveTextContent('开始时间不能晚于结束时间')
    expect(screen.getByRole('button', { name: '刷新日志' })).toBeDisabled()
  })

  it('discards stale results after a new actor filter', async () => {
    let oldResponse: (value: Response) => void = () => {}
    vi.stubGlobal('fetch', vi.fn((url: string) => url.includes('actor=ai') ? Promise.resolve(response(data)) : new Promise<Response>(resolve => { oldResponse = resolve })))
    render(<OperationAuditPage projects={[project]} onOpenTask={vi.fn()}/>)
    fireEvent.click(within(screen.getByLabelText('操作执行者')).getByRole('button', { name: 'AI' }))
    await screen.findByRole('button', { name: '查看日志：执行命令' })
    await act(async () => { oldResponse(response({ ...data, entries: [{ ...data.entries[0], id: 'old', summary: '过期结果' }] })) })
    expect(screen.queryByText('过期结果')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '查看日志：执行命令' })).toBeInTheDocument()
  })

  it('shows a fetch error without inventing history and keeps filters usable', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => response({ error: 'audit unavailable' }, 503)))
    render(<OperationAuditPage projects={[project]} onOpenTask={vi.fn()}/>)
    expect(await screen.findByRole('alert')).toHaveTextContent('audit unavailable')
    expect(screen.queryByText('执行命令')).not.toBeInTheDocument()
    expect(screen.getByLabelText('搜索操作日志')).toBeEnabled()
  })
})
