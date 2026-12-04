import {act,fireEvent,render,screen,within} from '@testing-library/react'
import {beforeEach,expect,it,vi} from 'vitest'
import ExecutionRoute from './ExecutionRoute'
import {fitRoute,initialRoute,layoutRoute,MAX_ZOOM,MIN_ZOOM,NODE_HEIGHT,NODE_WIDTH,routeEdgePath,routeNodeFrame,zoomAt} from './routeLayout'
import {callNodeID,executionGraph} from './executionGraph'
import type {CapabilityUse,Task,TaskNode} from './types'

const node=(id:string,depends_on:string[]=[],status='pending'):TaskNode=>({id,title:`节点 ${id}`,kind:'analysis',module:'backend',status,depends_on,summary:`${id} 的完整执行说明`,evidence_ids:[]})
const task:Task={id:'route-fixture',project_id:'p',name:'交互路由',module:'backend',entry:'https://synthetic.invalid',goal:'界面验收',status:'running',mode:'native',graph_version:1,nodes:[node('a',[],'completed'),node('b',['a'],'running'),{...node('c',['b']),evidence_ids:['evidence-1']}],events:[],evidence:[],findings:[],messages:[],report:'',created_at:'2026-10-23T00:00:00Z',updated_at:'2026-10-23T00:00:00Z'}
beforeEach(()=>{
 vi.spyOn(HTMLElement.prototype,'getBoundingClientRect').mockImplementation(function(this:HTMLElement){return{x:0,y:0,left:0,top:0,right:800,bottom:480,width:800,height:480,toJSON(){return{}}}})
})
it('lays out real dependencies, branch/merge and cyclic or missing references without losing nodes',()=>{
 const items=[node('d',['b','c']),node('b',['a']),node('a'),node('c',['a'])],layout=layoutRoute(items)
 expect(layout.a.x).toBeLessThan(layout.b.x);expect(layout.b.x).toBe(layout.c.x);expect(layout.b.y).not.toBe(layout.c.y);expect(layout.d.x).toBeGreaterThan(layout.c.x)
 const damaged=layoutRoute([node('x',['y']),node('y',['x']),node('z',['missing'])]);expect(Object.keys(damaged)).toHaveLength(3);expect(Object.values(damaged).every(p=>Number.isFinite(p.x)&&Number.isFinite(p.y))).toBe(true)
 const view=fitRoute(layout,1000,600);for(const p of Object.values(layout)){expect(p.x*view.zoom+view.x).toBeGreaterThanOrEqual(0);expect((p.x+NODE_WIDTH)*view.zoom+view.x).toBeLessThanOrEqual(1000);expect((p.y+NODE_HEIGHT)*view.zoom+view.y).toBeLessThanOrEqual(600)}
})
it('zooms around the cursor without shifting its world point and clamps the scale',()=>{
 const camera={x:40,y:-30,zoom:.8},point={x:320,y:160},next=zoomAt(camera,1.6,point)
 expect((point.x-next.x)/next.zoom).toBeCloseTo((point.x-camera.x)/camera.zoom);expect((point.y-next.y)/next.zoom).toBeCloseTo((point.y-camera.y)/camera.zoom)
 expect(zoomAt(camera,100,point).zoom).toBe(MAX_ZOOM);expect(zoomAt(camera,0,point).zoom).toBe(MIN_ZOOM)
})
it('opens long routes at a readable scale while fit-all remains available',()=>{
 const nodes=Array.from({length:30},(_,i)=>node(String(i),i?[String(i-1)]:[],'completed')),positions=layoutRoute(nodes)
 const initial=initialRoute(positions,nodes,900,500),full=fitRoute(positions,900,500)
 expect(initial.zoom).toBe(.85);expect(full.zoom).toBeLessThan(initial.zoom)
})
it('keeps the viewport stable during status polling and persists the per-task view',async()=>{
 vi.useFakeTimers()
 const {container,rerender,unmount}=render(<ExecutionRoute task={task} onEvidence={vi.fn()}/>),world=()=>container.querySelector('.route-world') as HTMLElement
 const before=world().style.transform;fireEvent.click(screen.getByRole('button',{name:'放大路由图'}));const zoomed=world().style.transform;expect(zoomed).not.toBe(before)
 rerender(<ExecutionRoute task={{...task,nodes:task.nodes.map(n=>({...n,status:'completed'}))}} onEvidence={vi.fn()}/>);expect(world().style.transform).toBe(zoomed)
 await act(()=>vi.advanceTimersByTimeAsync(300));const saved=JSON.parse(localStorage.getItem('baiz:route-view:route-fixture')!);expect(saved.view.zoom).toBeGreaterThan(0);unmount()
 const next=render(<ExecutionRoute task={task} onEvidence={vi.fn()}/>);expect((next.container.querySelector('.route-world') as HTMLElement).style.transform).toBe(zoomed)
})
it('allows keyboard panning and moving a node without changing execution dependencies',()=>{
 const fixture=structuredClone(task),{container}=render(<ExecutionRoute task={fixture} onEvidence={vi.fn()}/>),canvas=screen.getByRole('group',{name:'可缩放拖动的执行路径'})
 const before=(container.querySelector('.route-world') as HTMLElement).style.transform;fireEvent.keyDown(canvas,{key:'ArrowRight'});expect((container.querySelector('.route-world') as HTMLElement).style.transform).not.toBe(before)
 const first=screen.getByRole('button',{name:/节点 1：/}),left=parseFloat(first.style.left);fireEvent.keyDown(first,{key:'ArrowRight',altKey:true});expect(parseFloat(first.style.left)).toBe(left+20)
 expect(fixture.nodes).toEqual(task.nodes)
 fireEvent.click(screen.getByRole('button',{name:'自动整理节点布局'}));expect(parseFloat(first.style.left)).toBe(left)
})
it('shows complete node details and linked evidence, and restores focus/scroll after expanding',()=>{
 const evidence=vi.fn();render(<ExecutionRoute task={task} onEvidence={evidence}/>);fireEvent.click(screen.getByRole('button',{name:/节点 3：/}))
 const inspector=screen.getByRole('complementary',{name:'节点详情'});expect(within(inspector).getByText('c 的完整执行说明')).toBeInTheDocument();fireEvent.click(within(inspector).getByRole('button',{name:'查看 1 份证据'}));expect(evidence).toHaveBeenCalledOnce()
 const expand=screen.getByRole('button',{name:'展开画布'});expand.focus();document.body.style.overflow='auto';fireEvent.click(expand);expect(screen.getByRole('dialog',{name:'执行路径大画布'})).toBeInTheDocument();expect(document.body.style.overflow).toBe('hidden');fireEvent.keyDown(document,{key:'Escape'});expect(screen.queryByRole('dialog')).not.toBeInTheDocument();expect(document.body.style.overflow).toBe('auto');expect(expand).toHaveFocus();document.body.style.overflow=''
})

const use=(id:string,thread_id:string,parent_thread_id?:string):CapabilityUse=>({id,kind:'agent',capability_id:id,name:id,module:'backend',run_id:'run1',thread_id,parent_thread_id,status:'running',source:parent_thread_id?'native_agent':'runtime',created_at:task.created_at,updated_at:task.updated_at})
it('renders actual nested callers, keeps missing parents as associations and isolates resumed runs',()=>{
 const root=use('lead','root'),child=use('expert','child','root'),nested=use('validator','nested','child'),legacy={...use('legacy','unknown'),source:'native_agent'}
 const other={...use('next-lead','root'),run_id:'run2'},otherChild={...use('retry','child','root'),run_id:'run2'}
 const fixture={...task,capability_uses:[nested,legacy,root,child,other,otherChild]},graph=executionGraph(fixture)
 expect(graph.edges).toContainEqual({source:callNodeID('expert'),target:callNodeID('validator'),kind:'call'})
 expect(graph.edges).toContainEqual({source:callNodeID('lead'),target:callNodeID('expert'),kind:'call'})
 expect(graph.edges).toContainEqual({source:callNodeID('lead'),target:callNodeID('legacy'),kind:'association'})
 expect(graph.edges).toContainEqual({source:callNodeID('next-lead'),target:callNodeID('retry'),kind:'call'})
 render(<ExecutionRoute task={fixture} onEvidence={vi.fn()}/>);fireEvent.click(screen.getByRole('button',{name:/：expert，/}))
 const inspector=screen.getByRole('complementary',{name:'节点详情'});expect(within(inspector).getByText('调用方（已记录父线程）')).toBeInTheDocument();expect(within(inspector).getByRole('button',{name:/validator/})).toBeInTheDocument()
 fireEvent.click(screen.getByRole('checkbox',{name:'展开 Agent / Skill'}));expect(screen.queryByRole('button',{name:/：expert，/})).not.toBeInTheDocument()
})
it('adds live observations and updates their state without moving existing cards or the camera',()=>{
 const root=use('lead','root'),fixture={...task,capability_uses:[root]},view=render(<ExecutionRoute task={fixture} onEvidence={vi.fn()}/>),card=()=>screen.getByRole('button',{name:/：lead，/})
 fireEvent.keyDown(card(),{key:'ArrowLeft',altKey:true});const left=card().style.left,top=card().style.top,transform=view.container.querySelector('.route-world')!.getAttribute('style')
 const child=use('new-expert','child','root');view.rerender(<ExecutionRoute task={{...fixture,capability_uses:[root,child]}} onEvidence={vi.fn()}/> )
 expect(screen.getByRole('button',{name:/：new-expert，执行中/})).toBeInTheDocument();expect(card().style.left).toBe(left);expect(card().style.top).toBe(top);expect(view.container.querySelector('.route-world')!.getAttribute('style')).toBe(transform)
 view.rerender(<ExecutionRoute task={{...fixture,capability_uses:[root,{...child,status:'completed'}]}} onEvidence={vi.fn()}/>);expect(screen.getByRole('button',{name:/：new-expert，已完成/})).toBeInTheDocument()
})
it('offers multidirectional layouts, nonoverlapping radial cards and ports on all four sides',()=>{
 const nodes=[node('root'),...Array.from({length:8},(_,i)=>node(`child${i}`,['root']))],radial=layoutRoute(nodes,'radial')
 const center=radial.root;expect(Object.values(radial).some(p=>p.x<center.x)).toBe(true);expect(Object.values(radial).some(p=>p.x>center.x)).toBe(true);expect(Object.values(radial).some(p=>p.y<center.y)).toBe(true);expect(Object.values(radial).some(p=>p.y>center.y)).toBe(true)
 const points=Object.values(radial);for(let i=0;i<points.length;i++)for(let j=0;j<i;j++)expect(Math.abs(points[i].x-points[j].x)>=NODE_WIDTH||Math.abs(points[i].y-points[j].y)>=NODE_HEIGHT).toBe(true)
 expect(routeEdgePath({x:0,y:0},{x:0,y:300})).toMatch(/^M128,144 /);expect(routeEdgePath({x:0,y:300},{x:0,y:0})).toMatch(/^M128,300 /)
 render(<ExecutionRoute task={task} onEvidence={vi.fn()}/>);fireEvent.click(screen.getByRole('button',{name:'纵向'}));expect(screen.getByRole('button',{name:'纵向'})).toHaveAttribute('aria-pressed','true')
 const first=screen.getByRole('button',{name:/节点 1：/}),second=screen.getByRole('button',{name:/节点 2：/});expect(parseFloat(second.style.top)).toBeGreaterThan(parseFloat(first.style.top))
})

it('centers each caller over aligned descendants and separates supporting records from the Agent hierarchy',()=>{
 const fixture={...task,capability_uses:[use('lead','root'),use('expert','a','root'),use('peer1','b','root'),use('peer2','c','root'),use('nested1','d','a'),use('nested2','e','a'),{...use('instructions',''),kind:'skill',source:'skill_load',status:'loaded'}]}
 const graph=executionGraph(fixture),positions=layoutRoute(graph.nodes,'radial'),lead=positions[callNodeID('lead')],expert=positions[callNodeID('expert')],one=positions[callNodeID('nested1')],two=positions[callNodeID('nested2')]
 expect(one.x).toBe(two.x);expect(expert.y).toBe((one.y+two.y)/2);expect(one.x).toBeGreaterThan(expert.x);expect(expert.x).toBeGreaterThan(lead.x)
 expect(positions[callNodeID('peer1')].x).toBe(positions[callNodeID('peer2')].x);expect(positions[callNodeID('peer1')].x).toBeLessThan(lead.x)
 const calls=graph.nodes.filter(n=>n.kind==='agent'||n.kind==='subagent').map(n=>positions[n.id])
 expect(Math.max(...task.nodes.map(n=>positions[n.id].y+NODE_HEIGHT))).toBeLessThan(Math.min(...calls.map(p=>p.y)))
 expect(positions[callNodeID('instructions')].y).toBeGreaterThan(Math.max(...calls.map(p=>p.y+NODE_HEIGHT)))
 const mainFrame=routeNodeFrame('agent',lead),childFrame=routeNodeFrame('subagent',expert),skillFrame=routeNodeFrame('skill',positions[callNodeID('instructions')])
 expect(mainFrame.width).toBeGreaterThan(childFrame.width);expect(skillFrame.width).toBeLessThan(childFrame.width)
 const centered=fitRoute(positions,1000,600,lead)
 expect((lead.x+NODE_WIDTH/2)*centered.zoom+centered.x).toBe(500);expect((lead.y+NODE_HEIGHT/2)*centered.zoom+centered.y).toBe(300)
 const expanded=layoutRoute([...graph.nodes,{...node('new'),kind:'subagent',depends_on:[callNodeID('lead')]}],'radial',positions)
 expect(expanded[callNodeID('lead')]).toEqual(lead);expect([expert.x,positions[callNodeID('peer1')].x]).toContain(expanded.new.x)
})
