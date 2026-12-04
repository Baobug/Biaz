import {render,screen} from '@testing-library/react'
import {expect,it} from 'vitest'
import TokenUsageSummary,{cacheHitRate} from './TokenUsageSummary'
import type {TokenUsage} from './types'

const usage:TokenUsage={input_tokens:1000,output_tokens:200,cached_input_tokens:800,reasoning_output_tokens:0,total_tokens:1200,reported:true}
it('uses input tokens as the cache hit denominator and keeps total unchanged',()=>{
 render(<TokenUsageSummary usage={usage}/>);
 expect(screen.getByText('缓存命中率')).toBeInTheDocument()
 expect(screen.getByText('80.0%')).toBeInTheDocument()
 expect(screen.getByTitle('1,200 Tokens')).toHaveTextContent('1.2K')
})
it('distinguishes missing input from a reported cache miss',()=>{
 expect(cacheHitRate()).toBeNull()
 expect(cacheHitRate({...usage,input_tokens:0})).toBeNull()
 expect(cacheHitRate({...usage,reported:false})).toBeNull()
 expect(cacheHitRate({...usage,cached_input_tokens:0})).toBe(0)
 expect(cacheHitRate({...usage,cached_input_tokens:NaN})).toBeNull()
 expect(cacheHitRate({...usage,cached_input_tokens:2000})).toBe(100)
})
