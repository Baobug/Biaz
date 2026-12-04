import {act,fireEvent,render,screen,waitFor,within} from '@testing-library/react'
import {afterEach,expect,it,vi} from 'vitest'
import TaskSideQuestions from './TaskSideQuestions'
import {mergeQuestions,type SideQuestion} from './sideQuestionState'

class Stream{
 static all:Stream[]=[]
 onopen?:()=>void;onerror?:()=>void
 receive?:(e:MessageEvent)=>void
 close=vi.fn()
 constructor(public url:string){Stream.all.push(this)}
 addEventListener(_type:string,fn:(e:MessageEvent)=>void){this.receive=fn}
 send(q:SideQuestion){this.receive?.({data:JSON.stringify(q)} as MessageEvent)}
}
const row:SideQuestion={id:'q',request_id:'receipt',question:'还有什么缺口？',answer:'',status:'running',phase:'waiting_model',revision:1,snapshot_at:'2026-11-02T03:00:00Z',started_at:'2026-11-02T03:00:00Z'}
const response=(value:unknown)=>new Response(JSON.stringify(value),{status:200,headers:{'Content-Type':'application/json'}})
afterEach(()=>{vi.unstubAllGlobals();Stream.all=[]})

it('streams partial answers and real phases, then restores the send composer',async()=>{
 vi.stubGlobal('EventSource',Stream)
 vi.stubGlobal('fetch',vi.fn(async()=>response([row])))
 const {unmount}=render(<TaskSideQuestions taskId="task"/>)
 expect(await screen.findByText('等待模型响应')).toBeVisible()
 await waitFor(()=>expect(Stream.all).toHaveLength(1))
 expect(Stream.all[0].url).toContain('/task/side-questions/q?stream=1')
 act(()=>Stream.all[0].send({...row,answer:'已确认一项影响，',phase:'answering',revision:2}))
 expect(screen.getByText('已确认一项影响，')).toBeVisible()
 act(()=>Stream.all[0].send({...row,answer:'已确认一项影响，其他覆盖待补齐。',status:'completed',phase:'completed',revision:3}))
 expect(screen.getByText('已确认一项影响，其他覆盖待补齐。')).toBeVisible()
 expect(screen.queryByRole('button',{name:'停止回答'})).not.toBeInTheDocument()
 expect(screen.getByRole('button',{name:'发送'})).toBeDisabled()
 expect(Stream.all[0].close).toHaveBeenCalled()
 unmount()
})

it('supports enter, shift-enter and Chinese composition without duplicate sends',async()=>{
 let release!:(q:Response)=>void
 const fetcher=vi.fn(async(_url:RequestInfo|URL,init?:RequestInit)=>init?.method==='POST'?new Promise<Response>(resolve=>release=resolve):response([]))
 vi.stubGlobal('fetch',fetcher)
 render(<TaskSideQuestions taskId="task"/>)
 const input=screen.getByLabelText('追问内容')
 fireEvent.change(input,{target:{value:'解释这条链'}})
 fireEvent.keyDown(input,{key:'Enter',shiftKey:true})
 fireEvent.compositionStart(input);fireEvent.keyDown(input,{key:'Enter'});fireEvent.compositionEnd(input)
 expect(fetcher.mock.calls.filter(([,init])=>init?.method==='POST')).toHaveLength(0)
 fireEvent.keyDown(input,{key:'Enter'});fireEvent.keyDown(input,{key:'Enter'})
 expect(fetcher.mock.calls.filter(([,init])=>init?.method==='POST')).toHaveLength(1)
 expect(within(screen.getByRole('article',{name:'你的消息'})).getByText('解释这条链')).toBeVisible()
 fireEvent.change(input,{target:{value:'下一条还没发送'}})
 await act(async()=>release(response({...row,question:'解释这条链'})))
 expect(input).toHaveValue('下一条还没发送')
})

it('does not let late history or POST revisions erase streamed output',()=>{
 const latest={...row,answer:'保留真实的完整回答',status:'completed',revision:9}
 expect(mergeQuestions([latest],[row])).toEqual([latest])
 const optimistic={...row,id:'pending',status:'submitting'}
 const merged=mergeQuestions([optimistic],[{...row,status:'completed',answer:'完成',revision:3}])
 expect(merged).toHaveLength(1);expect(merged[0].id).toBe('q')
})

it('falls back to polling after stream failure while keeping the saved answer',async()=>{
 vi.stubGlobal('EventSource',Stream)
 const fetcher=vi.fn(async(url:RequestInfo|URL)=>response(String(url).endsWith('/q')?{...row,answer:'断线后已完成的回答',status:'completed',revision:5}:[{...row,answer:'已收到的部分',revision:2}]))
 vi.stubGlobal('fetch',fetcher)
 render(<TaskSideQuestions taskId="task"/>)
 expect(await screen.findByText('已收到的部分')).toBeVisible()
 await waitFor(()=>expect(Stream.all).toHaveLength(1))
 act(()=>Stream.all[0].onerror?.())
 expect(await screen.findByText('断线后已完成的回答')).toBeVisible()
 expect(Stream.all[0].close).toHaveBeenCalled()
})

it('closes the stream and ignores in-flight results when switching tasks',async()=>{
 vi.stubGlobal('EventSource',Stream)
 vi.stubGlobal('fetch',vi.fn(async(url:RequestInfo|URL)=>response(String(url).includes('/first/')?[row]:[])))
 const {rerender}=render(<TaskSideQuestions taskId="first"/>)
 expect(await screen.findByText(row.question)).toBeVisible()
 await waitFor(()=>expect(Stream.all).toHaveLength(1))
 const old=Stream.all[0]
 rerender(<TaskSideQuestions taskId="second"/>)
 act(()=>old.send({...row,answer:'不能混入新任务',revision:9}))
 expect(old.close).toHaveBeenCalled()
 expect(screen.queryByText('不能混入新任务')).not.toBeInTheDocument()
 expect(screen.queryByText(row.question)).not.toBeInTheDocument()
})

it('preserves scroll position while reading history and offers jump to latest',async()=>{
 vi.stubGlobal('EventSource',Stream);vi.stubGlobal('fetch',vi.fn(async()=>response([row])))
 render(<TaskSideQuestions taskId="task"/>)
 await screen.findByText(row.question);await waitFor(()=>expect(Stream.all).toHaveLength(1))
 const log=screen.getByRole('log',{name:'对话记录'})
 Object.defineProperties(log,{scrollHeight:{value:1200,configurable:true},clientHeight:{value:300,configurable:true}})
 log.scrollTop=200;fireEvent.scroll(log)
 act(()=>Stream.all[0].send({...row,answer:'新片段',revision:2}))
 expect(log.scrollTop).toBe(200)
 fireEvent.click(screen.getByRole('button',{name:'回到最新'}))
 expect(log.scrollTop).toBe(1200)
})

it('does not automatically fetch remote images embedded in model output',async()=>{
 vi.stubGlobal('fetch',vi.fn(async()=>response([{...row,status:'completed',answer:'![外部截图](https://example.invalid/proof.png)'}])))
 render(<TaskSideQuestions taskId="task"/>)
 const link=await screen.findByRole('link',{name:'查看图片：外部截图'})
 expect(link).toHaveAttribute('href','https://example.invalid/proof.png')
 expect(screen.queryByRole('img',{name:'外部截图'})).not.toBeInTheDocument()
})

it('creates a fresh request when asking the same question again after completion',async()=>{
 let count=0
 const fetcher=vi.fn(async(_url:RequestInfo|URL,init?:RequestInit)=>{if(init?.method!=='POST')return response([]);const body=JSON.parse(String(init.body));count++;return response({...row,id:`q-${count}`,request_id:body.request_id,question:body.question,answer:`回答${count}`,status:'completed'})})
 vi.stubGlobal('fetch',fetcher)
 render(<TaskSideQuestions taskId="task"/>)
 for(let n=1;n<=2;n++){fireEvent.change(screen.getByLabelText('追问内容'),{target:{value:'同一个问题'}});fireEvent.click(screen.getByRole('button',{name:'发送'}));expect(await screen.findByText(`回答${n}`)).toBeVisible()}
 const posts=fetcher.mock.calls.filter(([,init])=>init?.method==='POST').map(([,init])=>JSON.parse(String(init?.body)))
 expect(posts).toHaveLength(2);expect(posts[0].request_id).not.toBe(posts[1].request_id)
})

it('reuses the same receipt only when a submission acknowledgement was lost',async()=>{
 let count=0
 const fetcher=vi.fn(async(_url:RequestInfo|URL,init?:RequestInit)=>{if(init?.method!=='POST')return response([]);count++;if(count===1)throw Error('connection lost');const body=JSON.parse(String(init.body));return response({...row,request_id:body.request_id,question:body.question,answer:'已恢复回执',status:'completed'})})
 vi.stubGlobal('fetch',fetcher);render(<TaskSideQuestions taskId="task"/>)
 fireEvent.change(screen.getByLabelText('追问内容'),{target:{value:'重试这个问题'}});fireEvent.click(screen.getByRole('button',{name:'发送'}))
 fireEvent.click(await screen.findByRole('button',{name:'重试发送'}))
 expect(await screen.findByText('已恢复回执')).toBeVisible()
 const posts=fetcher.mock.calls.filter(([,init])=>init?.method==='POST').map(([,init])=>JSON.parse(String(init?.body)))
 expect(posts).toHaveLength(2);expect(posts[0].request_id).toBe(posts[1].request_id)
})
