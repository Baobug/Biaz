import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import WorkDirectorySettings, { type WorkDirectoryState } from './WorkDirectorySettings'

const state: WorkDirectoryState = { path: '/original', default_path: '/original', projects_path: '/original/workspaces', samples_path: '/original/samples', downloads_path: '/original/appstore-downloads', available: true, pending_exports: 0, failed_exports: 0 }
const response = (value: unknown, status = 200) => ({ ok: status < 400, status, json: async () => value }) as Response

describe('working directory settings', () => {
  it('opens the picker as a draft and saves only after explicit confirmation', async () => {
    const fetcher = vi.fn(async (path: string, init?: RequestInit) => response(path.endsWith('/select') ? { path: '/chosen folder', cancelled: false } : init?.method === 'PUT' ? { ...state, path: '/chosen folder', projects_path: '/chosen folder/workspaces', samples_path: '/chosen folder/samples' } : state))
    vi.stubGlobal('fetch', fetcher); render(<WorkDirectorySettings/>)
    await waitFor(() => expect(screen.getByLabelText('工作目录路径')).toHaveValue('/original'))
    fireEvent.click(screen.getByRole('button', { name: '选择文件夹' }))
    await waitFor(() => expect(screen.getByLabelText('工作目录路径')).toHaveValue('/chosen folder'))
    expect(fetcher.mock.calls.some(([, init]) => init?.method === 'PUT')).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: '保存目录' }))
    await waitFor(() => expect(fetcher).toHaveBeenCalledWith('/api/settings/work-directory', expect.objectContaining({ method: 'PUT', body: JSON.stringify({ path: '/chosen folder' }) })))
    expect(await screen.findByText('工作目录已保存，新项目与全局样本将使用该目录。')).toBeInTheDocument()
  })

  it('preserves an unsaved path across background refreshes and a cancelled picker', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('fetch', vi.fn(async (path: string) => response(path.endsWith('/select') ? { path: '', cancelled: true } : state)))
    await act(async () => { render(<WorkDirectorySettings/>); await Promise.resolve() })
    const input = screen.getByLabelText('工作目录路径')
    fireEvent.change(input, { target: { value: '/unsaved' } })
    await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
    expect(input).toHaveValue('/unsaved')
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: '选择文件夹' })); await Promise.resolve() })
    expect(input).toHaveValue('/unsaved')
  })

  it('keeps an active-work conflict visible and does not pretend the root changed', async () => {
    vi.stubGlobal('fetch', vi.fn(async (_path: string, init?: RequestInit) => init?.method === 'PUT' ? response({ error: '存在执行、排队、下载或采集操作' }, 409) : response(state)))
    render(<WorkDirectorySettings/>); await waitFor(() => expect(screen.getByLabelText('工作目录路径')).toHaveValue('/original'))
    fireEvent.change(screen.getByLabelText('工作目录路径'), { target: { value: '/next' } }); fireEvent.click(screen.getByRole('button', { name: '保存目录' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('存在执行、排队、下载或采集操作')
    expect(screen.getByText('/original/samples')).toBeInTheDocument()
    expect(screen.queryByText(/工作目录已保存/)).not.toBeInTheDocument()
  })

  it('surfaces unavailable storage and pending output recovery', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => response({ ...state, available: false, pending_exports: 2, failed_exports: 1 })))
    render(<WorkDirectorySettings/>)
    expect(await screen.findByRole('alert')).toHaveTextContent('当前工作目录不可用')
    expect(screen.getByRole('status')).toHaveTextContent('2 个任务的产出等待同步')
  })
})
