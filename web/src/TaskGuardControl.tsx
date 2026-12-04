import { Icon } from './Icon'

export default function TaskGuardControl({enabled, disabled, onChange,policy}:{enabled:boolean;disabled?:boolean;onChange?:(enabled:boolean)=>void;policy?:{revision:number;source:string}}) {
  return <div className={`task-guard-control ${enabled?'enabled':'disabled'}`}>
    <Icon name="shield" size={19}/>
    <div>
      {onChange ? <label className="runtime-check"><input type="checkbox" checked={enabled} disabled={disabled} onChange={event=>onChange(event.target.checked)}/>启用任务护栏</label> : <strong>任务护栏{enabled?'已开启':'已关闭'}</strong>}
      <p>{enabled?'服务端主动测试按任务策略检查；主、子 Agent 共用统一工具入口。本机产出与设备准备保留独立校验。':'关闭风险复核，工具与技能目录完整可用；任务归属、设备、路径和联网检查继续生效。'}</p>
      {enabled&&policy&&<span className="type-tag">服务端策略 v{policy.revision}{policy.source==='legacy_default'?' · 历史兼容':''}</span>}
      <small>{onChange?'首次入队后固定此设置，适用于任务的全部测试方向。':'执行与恢复均沿用首次入队前的设置。'} {enabled?'工作区路径检查与联网设置独立生效。':'宿主网络工具仍遵循联网设置，本机 Shell 无网络沙箱限制。'}</small>
    </div>
  </div>
}
