import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import GuardPage, { type GuardAuditEntry } from './GuardPage'

const projects = [
  { id: 'p1', name: '项目 A', description: '', scope: [], created_at: '2026-10-20T00:00:00Z' },
  { id: 'p2', name: '项目 B', description: '', scope: [], created_at: '2026-10-20T00:00:00Z' },
]
const entries: GuardAuditEntry[] = [
  {
    time: '2026-10-20T10:00:00Z', project_id: 'p1', project_name: '项目 A', task_id: 't1', task_name: '服务端验证',
    queue_id: 'queue-1', run_id: 'run-1', module: 'backend', kind: 'command',
    command: 'curl -X DELETE https://api.example.test/users/1', allowed: false,
    category: 'delete_method', rule: 'http_delete', reason: '删除请求方法需要人工确认', reviewed: false,
  },
  {
    time: '2026-10-20T10:01:00Z', project_id: 'p2', project_name: '项目 B', task_id: 't2', task_name: '客户端验证',
    queue_id: 'queue-2', run_id: 'run-2', module: 'reverse', kind: 'command',
    command: 'curl https://api.example.test/users/1/remove', allowed: true,
    category: 'delete_endpoint', rule: 'delete_endpoint_review', reason: '单个自有资源', reviewed: true, judge_reason: '允许最小验证',
  },
]

function auditResponse(url: string) {
  const params = new URL(url, 'http://local').searchParams
  const projectId = params.get('project_id')
  const result = params.get('result')
  const scoped = entries.filter(entry => !projectId || entry.project_id === projectId)
  const matched = scoped.filter(entry => result === 'blocked' ? !entry.allowed : result === 'reviewed' ? entry.reviewed : true)
  return {
    entries: matched, total: matched.length, requests: scoped.length,
    blocked: scoped.filter(entry => !entry.allowed).length, reviewed: scoped.filter(entry => entry.reviewed).length,
    limit: 200, offset: 0,
  }
}

describe('guard audit page', () => {
  it('shows blocked and reviewed entries and filters by project', async () => {
    const fetcher = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input)
      return { ok: true, status: 200, json: async () => url.startsWith('/api/guard/audit') ? auditResponse(url) : {} } as Response
    })
    vi.stubGlobal('fetch', fetcher)
    const open = vi.fn()
    render(<GuardPage projects={projects} onOpenTask={open}/>)
    await screen.findByText('DELETE 请求方法')
    expect(screen.getAllByText('已拦截').length).toBeGreaterThan(0)
    expect(screen.getByText('curl -X DELETE https://api.example.test/users/1')).toBeInTheDocument()
    expect(screen.getByText(/删除请求方法需要人工确认/)).toBeInTheDocument()
    expect(screen.getByText('删除类接口')).toBeInTheDocument()

    const filter = screen.getByLabelText('按项目筛选')
    fireEvent.change(filter, { target: { value: 'p1' } })
    await waitFor(() => expect(screen.queryByText('删除类接口')).not.toBeInTheDocument())
    expect(fetcher.mock.calls.some(([url]) => String(url).includes('project_id=p1'))).toBe(true)
    expect(screen.getByText('DELETE 请求方法')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '拦截' }))
    await waitFor(() => expect(fetcher.mock.calls.some(([url]) => String(url).includes('result=blocked'))).toBe(true))
    fireEvent.click(screen.getByRole('button', { name: /查看任务/ }))
    expect(open).toHaveBeenCalledWith('p1', 't1')
  })

  it('explains that simulation runs do not create guard records', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true, status: 200, json: async () => ({ entries: [], total: 0, requests: 0, blocked: 0, reviewed: 0, limit: 200, offset: 0 }) }) as Response))
    render(<GuardPage projects={projects} onOpenTask={vi.fn()}/>)
    await screen.findByText('还没有护栏审批记录')
    expect(screen.getByText(/模拟执行不会产生记录/)).toBeInTheDocument()
  })
})
