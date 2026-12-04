import { defaultTaskGoals, taskGoalNames } from './taskGoals'
import type { TaskModule } from './types'

export default function TaskGoalField({ module, value, onChange, hasDirection }: {
  module: TaskModule
  value: string
  onChange: (value: string) => void
  hasDirection: boolean
}) {
  const isDefault = value === defaultTaskGoals[module]
  return <div className="task-goal-field">
    <div className="task-goal-heading">
      <label htmlFor="task-goal">终点 / 验收目标</label>
      <button type="button" className="button" disabled={!hasDirection || isDefault} onClick={() => onChange(defaultTaskGoals[module])}>恢复默认目标</button>
    </div>
    <span className="field-hint" id="task-goal-hint">
      {hasDirection ? `${taskGoalNames[module]} · ${isDefault ? '默认目标' : '自定义目标'}。可直接修改；切换方向会保留各方向在当前表单中的草稿。` : '请先选择测试方向，系统将填入对应目标。'}
    </span>
    <p className="field-hint">宿主会持续核对验收目标；候选处理结束后，按证据缺口安排下一轮，需要登录等人工条件时明确等待。</p>
    <textarea id="task-goal" aria-describedby="task-goal-hint" value={hasDirection ? value : ''} onChange={event => onChange(event.target.value)} disabled={!hasDirection} required rows={10} maxLength={4000} placeholder="描述覆盖目标、动态验证要求和交付物"/>
  </div>
}
