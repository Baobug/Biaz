import {fireEvent,render,screen} from '@testing-library/react'
import {afterEach,expect,it,vi} from 'vitest'
import TaskModelCalls from './TaskModelCalls'

afterEach(()=>vi.unstubAllGlobals())

it.each([[8192,'本轮达到输出上限：8192/8192 tokens。'],[4000,'本轮输出未完成。']])('distinguishes an observed output limit from other incomplete calls (%s)',async(output,expected)=>{
 const row={id:'call',model:'fixture',operation:'turn',status:'incomplete',started_at:'2026-11-20T06:03:30Z',duration_ms:100,usage:{output_tokens:output}}
 vi.stubGlobal('fetch',vi.fn(async(input:RequestInfo|URL)=>new Response(JSON.stringify(String(input).includes('/model-calls/')?{...row,request:{MaxOutput:8192}}:[row]))))
 render(<TaskModelCalls taskId="task"/>)
 fireEvent.click(screen.getByText('模型调用诊断'))
 fireEvent.click(await screen.findByRole('button',{name:'查看请求'}))
 expect(await screen.findByText(`${expected}本轮未执行工具。`)).toBeVisible()
})

it('reports an unset output limit with observed usage instead of guessing a cap',async()=>{
 const row={id:'call',model:'fixture',operation:'turn',status:'incomplete',started_at:'2026-11-20T06:03:30Z',duration_ms:100,usage:{output_tokens:8192,reasoning_output_tokens:8189}}
 vi.stubGlobal('fetch',vi.fn(async(input:RequestInfo|URL)=>new Response(JSON.stringify(String(input).includes('/model-calls/')?row:[row]))))
 render(<TaskModelCalls taskId="task"/>)
 fireEvent.click(screen.getByText('模型调用诊断'))
 fireEvent.click(await screen.findByRole('button',{name:'查看请求'}))
 expect(await screen.findByText('本轮输出未完成（未指定上限，由服务端决定）。已用 8192 tokens。其中推理用量为 8189 tokens。本轮未执行工具。')).toBeVisible()
})

it('shows rejected raw responses for diagnosis without treating them as a successful result',async()=>{
 const row={id:'call',model:'fixture',operation:'turn',status:'invalid',started_at:'2026-11-02T03:00:00Z',duration_ms:10}
 vi.stubGlobal('fetch',vi.fn(async(input:RequestInfo|URL)=>new Response(JSON.stringify(String(input).includes('/model-calls/')?{...row,error:'invalid tool batch',rejected_response:'{"arguments":"synthetic-invalid-arguments"}'}:[row]),{status:200,headers:{'Content-Type':'application/json'}})))
 render(<TaskModelCalls taskId="task"/>)
 fireEvent.click(screen.getByText('模型调用诊断'))
 expect(await screen.findByText('响应无效')).toBeVisible()
 fireEvent.click(screen.getByRole('button',{name:'查看请求'}))
 expect(await screen.findByText('invalid tool batch')).toBeVisible()
 fireEvent.click(screen.getByText('响应与部分输出'))
 expect(screen.getByText(/synthetic-invalid-arguments/)).toBeVisible()
})
