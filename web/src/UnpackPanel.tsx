import { useEffect, useState } from 'react'
import { api } from './api'
import type { Task } from './types'
import './unpack.css'

export type UnpackMutate = <T>(key: string, path: string, body: unknown, message: string) => Promise<T | undefined>

type LocalEmulator = { name: string; running?: boolean; serial?: string; state?: string; launching?: boolean; error?: string }
type LocalEmulators = { available: boolean; error?: string; emulators: LocalEmulator[] }

const activeStates = ['queued', 'provisioning', 'running', 'verifying']
const statusNames: Record<string, string> = { queued: '等待开始', provisioning: '准备模拟器', running: '脱壳执行中', verifying: '校验产物', completed: '脱壳完成', failed: '脱壳失败', cancelled: '已取消' }
const methodNames: Record<string, string> = { zero_injection: '零注入内存 Dump', frida_dexdump: 'frida-dexdump 回退', not_required: '无需脱壳（业务不在 dex）', unknown: '未知' }

export default function UnpackPanel({ task, busy, mutate, onReviewOriginal }: { task: Task; busy: string; mutate: UnpackMutate; onReviewOriginal: () => void }) {
  const unpack = task.unpack
  const active = !!unpack && activeStates.includes(unpack.status)
  const [emulators, setEmulators] = useState<LocalEmulators>()
  const [emulatorError, setEmulatorError] = useState('')
  useEffect(() => {
    if (active || unpack?.status === 'completed') return
    let live = true
    setEmulators(undefined)
    api<LocalEmulators>(`/api/devices/local-emulators?task_id=${encodeURIComponent(task.id)}`)
      .then(value => { if (live) setEmulators(value) })
      .catch((error: unknown) => { if (live) setEmulatorError(error instanceof Error ? error.message : '本机模拟器检查失败') })
    return () => { live = false }
  }, [task.id, active, unpack?.status])

  if (active) {
    return <section className="task-paused-note">
      <strong>正在脱壳 · {statusNames[unpack.status] || unpack.status}，任务保持暂停</strong>
      <p>{unpack.stage || '后台正在准备脱壳环境'}。脱壳完成后自动恢复主任务；中途取消会保留原包与已产出文件，可重试。</p>
      <p className="field-hint">
        {unpack.emulator_serial ? `模拟器 ${unpack.emulator_serial}` : unpack.emulator ? `AVD ${unpack.emulator}` : '模拟器准备中'}
        {unpack.sdk_job_id && ` · SDK 作业 ${unpack.sdk_job_id}`}
        {!!unpack.dex_files?.length && ` · 已产出 ${unpack.dex_files.length} 个 DEX`}
      </p>
      <div className="unpack-actions">
        <button className="button" disabled={!!busy} onClick={() => void mutate(`unpack-cancel-${task.id}`, `/api/tasks/${task.id}/unpack/cancel`, {}, '已请求取消脱壳作业')}>取消脱壳</button>
      </div>
    </section>
  }

  if (unpack?.status === 'completed') {
    return <section className="task-paused-note">
      <strong>脱壳完成 · {methodNames[unpack.method || 'unknown']}</strong>
      {unpack.artifact_sample_id
        ? <p>客户端静态逆向将使用脱壳样本 <code>sample:{unpack.artifact_sample_id}</code>（{unpack.dex_files?.length || 0} 个 DEX，{unpack.class_count || 0} 个类）。覆盖率以事实文件为准，VMP/抽取壳未恢复的方法体不视为已恢复。</p>
        : <p>该样本业务载体不在 dex，无需脱壳；已保留原包继续分析。</p>}
      <p className="field-hint">脱壳包未签名，仅用于静态分析，不会安装到设备；动态安装与流量验证仍使用原包。{unpack.error && ` ${unpack.error}`}</p>
    </section>
  }

  const previous = unpack && (unpack.status === 'failed' || unpack.status === 'cancelled') ? unpack : undefined
  const checking = emulators === undefined && !emulatorError
  const noEmulator = !!emulators && (!emulators.available || emulators.emulators.length === 0)
  const hint = emulatorError || emulators?.error || (noEmulator
    ? '本机未发现可用 AVD，请改用新建模拟器。'
    : emulators?.available
      ? `本机已发现 ${emulators.emulators.length} 个 AVD，将自动启动并注册。`
      : '新建模拟器将下载系统镜像并创建 AVD，耗时较长；脱壳完成后自动恢复任务。')
  return <section className="task-paused-note">
    <strong>发现疑似加固标记，任务尚未入队</strong>
    <p>{task.packing_review}。文件名是线索，不代表已确认壳类型。可以脱壳后继续静态逆向，或保持暂停、按原包审查。</p>
    {previous && <p className="field-hint">上次脱壳{previous.status === 'cancelled' ? '已取消' : '失败'}：{previous.error || '未提供原因'}。可重试，或改为按原包继续。</p>}
    <div className="unpack-actions" role="group" aria-label="脱壳选择">
      <button className="button" disabled={!!busy} onClick={onReviewOriginal}>不脱壳，继续审查原包</button>
      <button className="button primary" aria-label="用本机模拟器脱壳" disabled={!!busy || checking || noEmulator} onClick={() => void mutate(`unpack-${task.id}`, `/api/tasks/${task.id}/unpack`, { strategy: 'existing' }, '已请求使用本机模拟器脱壳')}>{checking ? '正在检查本机模拟器…' : '用本机模拟器脱壳'}</button>
      <button className="button" disabled={!!busy} onClick={() => void mutate(`unpack-${task.id}`, `/api/tasks/${task.id}/unpack`, { strategy: 'new' }, '已请求新建模拟器脱壳，后台将下载镜像并创建 AVD')}>新建模拟器并脱壳</button>
    </div>
    <p className="field-hint">{hint}</p>
  </section>
}
