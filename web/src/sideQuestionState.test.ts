import {expect,it} from 'vitest'
import {mergeQuestions,questionStatus,type SideQuestion} from './sideQuestionState'

const base:SideQuestion={id:'q',question:'fixture',answer:'partial',status:'running',snapshot_at:'2026-11-02T00:00:00Z'}
it('keeps historical terminal answers intact when a legacy running response arrives late',()=>{
 const completed={...base,status:'completed',answer:'complete answer'}
 expect(mergeQuestions([completed],[base])).toEqual([completed])
 expect(mergeQuestions([base],[{...base,answer:''}])).toEqual([base])
})
it('accepts a recovered terminal status even when an old host did not increment revision',()=>{
 const running={...base,revision:4}
 const interrupted={...running,status:'interrupted',phase:'interrupted'}
 expect(mergeQuestions([running],[interrupted])).toEqual([interrupted])
 expect(questionStatus(interrupted)).toBe('回答已中断')
 expect(questionStatus({...interrupted,phase:'stopped'})).toBe('已停止回答')
})
it('uses actual phases and does not infer completion merely from partial text',()=>{
 expect(questionStatus({...base,phase:'correcting'})).toBe('正在修正响应')
 expect(questionStatus(base)).toBe('正在生成回答')
 expect(questionStatus({...base,answer:''})).toBe('整理任务上下文')
})
