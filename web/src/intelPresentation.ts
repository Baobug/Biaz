import type {Intelligence,IntelDetails} from './types'

export type IntelImportance=NonNullable<IntelDetails['value_level']>
export const importanceLabels:Record<IntelImportance,string>={high:'高',medium:'中',low:'低',unknown:'待评估',none:'暂无明确价值'}
export const importanceOrder:IntelImportance[]=['high','medium','low','unknown','none']
export function intelImportance(item:Intelligence):IntelImportance{
 const value=item.details?.value_level
 return value&&Object.hasOwn(importanceLabels,value)?value:'unknown'
}

export function intelMetadataText(value:unknown):string{if(typeof value==='string')return value;if(Array.isArray(value))return value.map(intelMetadataText).join('\n');if(value&&typeof value==='object')return Object.values(value).map(intelMetadataText).join('\n');return ''}
