import type {ReactNode} from 'react'
import {Icon} from './Icon'
import type {TokenUsage} from './types'

export function tokenNumber(value:number){return new Intl.NumberFormat('en-US',{notation:value>=1000?'compact':'standard',maximumFractionDigits:2}).format(value||0)}
export function cacheHitRate(usage?:TokenUsage){
 if(!usage?.reported||!Number.isFinite(usage.input_tokens)||usage.input_tokens<=0||!Number.isFinite(usage.cached_input_tokens)||usage.cached_input_tokens<0)return null
 return Math.min(100,usage.cached_input_tokens/usage.input_tokens*100)
}
export default function TokenUsageSummary({usage,scope='本任务',children}:{usage?:TokenUsage;scope?:string;children?:ReactNode}){
 const known=usage?.reported,total=usage?.total_tokens||0
 const hitRate=cacheHitRate(usage)
 return <section className="ai-usage-summary" aria-label={`${scope} AI Token 消耗`}>
  <div className="ai-usage-metrics">
   <div className="ai-usage-total"><Icon name="activity" size={17}/><span>{scope} AI 消耗</span><strong title={`${total.toLocaleString('zh-CN')} Tokens`}>{known?tokenNumber(total):'尚无上报'}</strong>{known&&<small>Tokens</small>}</div>
   <dl>{[['输入',usage?.input_tokens],['输出',usage?.output_tokens],['缓存输入',usage?.cached_input_tokens]].map(([label,value])=><div key={label}><dt>{label}</dt><dd title={String(value||0)}>{known?tokenNumber(Number(value)||0):'—'}</dd></div>)}<div><dt>缓存命中率</dt><dd title="累计缓存输入 ÷ 累计输入；缓存已包含在输入中">{hitRate===null?'—':`${hitRate.toFixed(1)}%`}</dd></div></dl>
   <span className="ai-usage-note">按模型上报统计，缓存已包含在输入中{!known?'；未上报的历史用量不估算':'；历史缺失的缓存字段不补估'}</span>
  </div>
  {children}
 </section>
}
