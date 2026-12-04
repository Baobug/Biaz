import {describe,it,expect,vi} from 'vitest'
import {detectDefaultsProgress,type DefaultsProgress} from './defaultsProgress'
describe('real defaults progress stream',()=>{
 it('handles split UTF-8 frames and requires a committed final result',async()=>{
  const result={report:{seeded:['skills/new']},status:{items:[{id:'new'}]}}
  const data=[{phase:'scanning',message:'检测中',completed:0,total:1},{phase:'installing',message:'准备安装技能',completed:1,total:1},{phase:'complete',message:'安装提交成功',completed:1,total:1,result}].map(e=>`data: ${JSON.stringify(e)}\n\n`).join('')
  const bytes=new TextEncoder().encode(data);const body=new ReadableStream({start(controller){for(let offset=0;offset<bytes.length;offset+=7)controller.enqueue(bytes.slice(offset,offset+7));controller.close()}})
  vi.stubGlobal('fetch',vi.fn(async()=>new Response(body,{headers:{'Content-Type':'text/event-stream'}})))
  const rows:DefaultsProgress[]=[];expect(await detectDefaultsProgress(e=>rows.push(e))).toEqual(result);expect(rows.map(e=>e.message)).toEqual(['检测中','准备安装技能','安装提交成功'])
 })
 it('does not claim installation after a disconnected or failed stream',async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>new Response('data: {"phase":"installing","message":"准备","completed":1,"total":1}\n\n',{headers:{'Content-Type':'text/event-stream'}})))
  await expect(detectDefaultsProgress(()=>{})).rejects.toThrow('尚未确认安装结果')
 })
})
