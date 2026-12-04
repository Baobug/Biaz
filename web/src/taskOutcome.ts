import type {Finding,Task} from './types'

const severityOrder=['critical','high','medium','low','info']
export function confirmedTaskFindings(task:Task):Finding[]{
 if(task.mode==='simulation')return []
 return (task.findings||[]).filter(f=>f.verdict==='verified_dynamic'&&f.dynamic_validation?.status==='verified'&&!!f.dynamic_validation.detail&&(f.dynamic_validation.evidence_ids||[]).some(id=>(task.evidence||[]).some(e=>e.id===id&&e.kind!=='simulation')))
  .sort((a,b)=>{const rank=(s:string)=>{const i=severityOrder.indexOf(s);return i<0?severityOrder.length:i};return rank(a.severity)-rank(b.severity)})
}

// Pick a prose observation, rather than the host's run/candidate bookkeeping or
// a proposed hypothesis. Full text is preserved in the finding and review.
function proseParagraph(raw:string):string{
 for(const block of raw.split(/\n\s*\n/)){
  let text=block.split(/\n\s*(?:\d+[)）.、]|[-*]\s)/)[0].trim()
  text=text.replace(/^复现候选\s+\S+\s*[（(][^\n]*?[）)]\s*[：:]\s*/,'')
  const result=text.match(/^(?:reproduced|复现)\s*([（(][^\n]*[）)])?\s*[：:]\s*(.*)$/i)
  if(result){if(!result[2].trim())continue;text=[result[1],result[2]].filter(Boolean).join(' ')}
  text=text.replace(/\s+/g,' ').trim()
  // Runtime ids, proof packet dumps, and bare machine payloads do not make a
  // useful short explanation. They remain accessible in the original records.
  if(!text||/^(?:reproduced|not_reproduced|blocked|\d+[)）.、]|\{|\[)/i.test(text)||/\b(?:runtime_run|probe_event|command|flow|ui_snapshot|ui_action)_[a-z0-9_-]+/i.test(text)||/[A-Za-z0-9_+/=-]{80,}/.test(text))continue
  return text
 }
 return ''
}

export function findingOutcomeText(task:Task,finding:Finding):string{
 const refs=new Set([...(finding.evidence_ids||[]),...(finding.dynamic_validation?.evidence_ids||[])])
 const contributorList:string[]=finding.acceptance?.match(/原始候选[：:]\s*([^；;]+)/)?.[1].match(/[A-Za-z0-9_-]+/g)||[]
 const candidates=(task.validation?.candidates||[]).filter(c=>contributorList.includes(c.finding_id)&&c.status==='reproduced'&&(c.evidence_ids||[]).some(id=>refs.has(id)))
 const sources=[...candidates.map(c=>c.detail||''),finding.analysis?.impact||'',finding.dynamic_validation?.detail||'',finding.description,finding.analysis?.cause||'']
 for(const source of sources){
  const text=proseParagraph(source)
  if(text)return text
 }
 return ''
}

export function shortOutcomeText(raw:string,max=240):string{
 const chars=Array.from(raw)
 if(chars.length<=max)return raw
 const preview=chars.slice(0,max).join('')
 // Keep the leading premise and lab qualifier; the ellipsis signals that the
 // complete record, including later limitations, is available in the details.
 const boundary=Math.max(preview.lastIndexOf('。'),preview.lastIndexOf('；'))
 return (boundary>=max/2?preview.slice(0,boundary+1):preview)+'…'
}
