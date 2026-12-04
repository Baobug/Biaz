import {render,screen} from '@testing-library/react'
import {expect,it} from 'vitest'
import CapabilityTrace from './CapabilityTrace'
it('distinguishes loaded instructions from completed Agent runs and keeps missing history explicit',()=>{
 const {rerender}=render(<CapabilityTrace/>);
 expect(screen.getByText(/暂无可核验的调用记录/)).toBeInTheDocument()
 rerender(<CapabilityTrace items={[
  {id:'a',kind:'agent',capability_id:'lead',name:'服务端总览',module:'backend',run_id:'run',status:'completed',source:'runtime',created_at:'2026-10-23T01:00:00Z',updated_at:'2026-10-23T01:01:00Z'},
  {id:'s',kind:'skill',capability_id:'api',name:'接口分析',module:'backend',run_id:'run',status:'loaded',source:'skill_load',created_at:'2026-10-23T01:00:30Z',updated_at:'2026-10-23T01:00:30Z'},
 ]}/>);
 expect(screen.getByText('1 个 Agent 运行 · 1 次 Skill 载入')).toBeInTheDocument()
 expect(screen.getByText('已载入')).toBeInTheDocument();expect(screen.getByText('已结束')).toBeInTheDocument()
 expect(screen.getByText(/不代表分析或验证已完成/)).toBeInTheDocument()
})
