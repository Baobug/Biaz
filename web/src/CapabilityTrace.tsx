import {beijingTime} from './time'
import {Icon} from './Icon'
import type {CapabilityUse} from './types'
const states:Record<string,string>={loaded:'已载入',running:'执行中',completed:'已结束',failed:'失败',cancelled:'已停止',paused:'已暂停',interrupted:'已中断'}
const modules:Record<string,string>={backend:'服务端',reverse:'客户端',validation:'动态验证'}
export default function CapabilityTrace({items=[]}:{items?:CapabilityUse[]}){
 return <section className="capability-trace" aria-label="实际 Skill 与 Agent 调用"><header><strong><Icon name="route" size={15}/>实际调用记录</strong><span>{items.filter(i=>i.kind==='agent').length} 个 Agent 运行 · {items.filter(i=>i.kind==='skill').length} 次 Skill 载入</span></header>{items.length?<ol>{items.map(item=><li key={item.id}><span className={`capability-kind kind-${item.kind}`}>{item.kind==='skill'?'Skill':'Agent'}</span><div><strong>{item.name||item.capability_id}</strong><small>{modules[item.module]||item.module}{item.node_id?' · 关联节点':''}{item.detail?` · ${item.detail}`:''}</small></div><span className={`capability-status state-${item.status}`}>{states[item.status]||item.status}</span><time title={beijingTime(item.created_at,'full')}>{beijingTime(item.created_at,'time')}</time></li>)}</ol>:<p>暂无可核验的调用记录。只展示实际运行或载入，不把可用能力目录视为已调用。</p>}<footer>Skill 载入表示读取了指令，不代表分析或验证已完成；历史没有记录的调用不补造。</footer></section>
}
