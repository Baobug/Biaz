import type {TaskNode} from './types'

export type Point={x:number;y:number}
export type Camera=Point&{zoom:number}
export type RouteLayout='radial'|'horizontal'|'vertical'
type LayoutNode=Pick<TaskNode,'id'|'depends_on'|'status'>&{kind?:string}
export const NODE_WIDTH=256,NODE_HEIGHT=144,MIN_ZOOM=.1,MAX_ZOOM=2.5
export const clampZoom=(zoom:number)=>Math.max(MIN_ZOOM,Math.min(MAX_ZOOM,zoom))

// A tidy mind map: the lead stays on the center line, peer branches share
// columns, and each parent sits at the vertical midpoint of its descendants.
// Phase/Skill records occupy separate horizontal lanes above/below the calls.
function layoutCentered(nodes:LayoutNode[]):Record<string,Point>{
 const hasAgents=nodes.some(node=>node.kind==='agent'||node.kind==='subagent')
 const calls=hasAgents?nodes.filter(node=>node.kind==='agent'||node.kind==='subagent'):nodes
 const ids=new Set(calls.map(node=>node.id)),links=new Map<string,string[]>(),parents=new Map<string,string>()
 for(const node of calls){
  if(node.kind==='agent')continue
  const parent=node.depends_on.find(id=>ids.has(id)&&id!==node.id)
  if(parent){parents.set(node.id,parent);links.set(parent,[...(links.get(parent)||[]),node.id])}
 }
 const tree=new Map<string,string[]>(),seen=new Set<string>(),roots:LayoutNode[]=[],order:string[]=[]
 const candidates=[...calls.filter(node=>node.kind==='agent'),...calls.filter(node=>!parents.has(node.id)),...calls]
 for(const root of candidates){
  if(seen.has(root.id))continue
  roots.push(root);seen.add(root.id)
  const queue=[root.id]
  for(let i=0;i<queue.length;i++){
   const id=queue[i];order.push(id)
   for(const child of links.get(id)||[])if(!seen.has(child)){
    seen.add(child);tree.set(id,[...(tree.get(id)||[]),child]);queue.push(child)
   }
  }
 }
 const weights=new Map<string,number>()
 for(const id of [...order].reverse())weights.set(id,Math.max(1,(tree.get(id)||[]).reduce((sum,child)=>sum+weights.get(child)!,0)))
 const positions:Record<string,Point>={},row=NODE_HEIGHT+72,column=NODE_WIDTH+112
 const branch=(id:string,side:number,depth:number,top:number)=>{
  positions[id]={x:side*depth*column,y:top+(weights.get(id)!-1)*row/2}
  let cursor=top
  for(const child of tree.get(id)||[]){branch(child,side,depth+1,cursor);cursor+=weights.get(child)!*row}
 }
 let sectionTop=0
 for(const root of roots){
  const sides=[{items:[] as string[],weight:0},{items:[] as string[],weight:0}]
  for(const id of tree.get(root.id)||[]){const side=sides[0].weight<=sides[1].weight?sides[0]:sides[1];side.items.push(id);side.weight+=weights.get(id)!}
  const height=Math.max(1,...sides.map(side=>side.weight)),center=sectionTop+(height-1)*row/2
  positions[root.id]={x:0,y:center}
  sides.forEach((side,index)=>{
   let top=center-(side.weight-1)*row/2
   for(const id of side.items){branch(id,index===0?1:-1,1,top);top+=weights.get(id)!*row}
  })
  sectionTop+=height*row+160
 }
 if(hasAgents){
  const values=Object.values(positions),top=Math.min(0,...values.map(p=>p.y)),bottom=Math.max(0,...values.map(p=>p.y))
  const phases=nodes.filter(node=>node.kind!=='agent'&&node.kind!=='subagent'&&node.kind!=='skill')
  const skills=nodes.filter(node=>node.kind==='skill')
  const lane=(items:LayoutNode[],above:boolean)=>{
   const columns=Math.min(4,items.length),rows=Math.ceil(items.length/4)
   items.forEach((node,index)=>{
    const r=Math.floor(index/4),count=Math.min(columns,items.length-r*4)
    positions[node.id]={x:(index%4-(count-1)/2)*(NODE_WIDTH+48),y:above?top-208-(rows-r-1)*176:bottom+208+r*176}
   })
  }
  lane(phases,true);lane(skills,false)
 }
 return positions
}

// Rank by dependencies rather than array order. Cycles / missing references
// stay visible as supplied; viewing a plan never rewrites its execution graph.
export function layoutRoute(nodes:LayoutNode[],mode:RouteLayout='horizontal',previous:Record<string,Point>={}):Record<string,Point>{
 const ids=new Set(nodes.map(n=>n.id)),ranks=new Map<string,number>(),waiting=new Map<string,number>(),children=new Map<string,string[]>()
 for(const node of nodes){const deps=[...new Set(node.depends_on||[])].filter(id=>ids.has(id));waiting.set(node.id,deps.length);for(const id of deps)children.set(id,[...(children.get(id)||[]),node.id])}
 const queue=nodes.filter(n=>!waiting.get(n.id)).map(n=>n.id)
 for(let i=0;i<queue.length;i++){const id=queue[i];ranks.set(id,ranks.get(id)||0);for(const child of children.get(id)||[]){ranks.set(child,Math.max(ranks.get(child)||0,(ranks.get(id)||0)+1));waiting.set(child,(waiting.get(child)||0)-1);if(!waiting.get(child))queue.push(child)}}
 const processed=new Set(queue),cycleRank=Math.max(0,...ranks.values())+1
 for(const node of nodes)if(!processed.has(node.id))ranks.set(node.id,cycleRank)
 const columns=new Map<number,LayoutNode[]>()
 for(const node of nodes){const rank=ranks.get(node.id)||0;columns.set(rank,[...(columns.get(rank)||[]),node])}
 const rows=Math.max(1,...[...columns.values()].map(items=>items.length)),positions:Record<string,Point>={}
 for(const [rank,items]of columns)items.forEach((node,index)=>{positions[node.id]={x:48+rank*(NODE_WIDTH+92),y:48+((rows-items.length)/2+index)*(NODE_HEIGHT+48)}})
 if(mode==='vertical')for(const p of Object.values(positions)){const x=p.x,y=p.y;p.x=(y-48)/(NODE_HEIGHT+48)*(NODE_WIDTH+64);p.y=(x-48)/(NODE_WIDTH+92)*(NODE_HEIGHT+100)}
 if(mode==='radial')Object.assign(positions,layoutCentered(nodes))

 // New observations are placed around existing cards. Polling cannot move a
 // card the user was reading; explicit layout changes start with no anchors.
 const anchored:Record<string,Point>={}
 for(const node of nodes)if(previous[node.id])anchored[node.id]=previous[node.id]
 for(const node of nodes){
  if(anchored[node.id])continue
  const preferred=positions[node.id];let p=preferred,attempt=0
  const overlaps=()=>Object.values(anchored).some(q=>Math.abs(p.x-q.x)<NODE_WIDTH+36&&Math.abs(p.y-q.y)<NODE_HEIGHT+36)
  while(overlaps()&&attempt<2000){attempt++;const row=Math.ceil(attempt/2)*(attempt%2?1:-1);p={x:preferred.x,y:preferred.y+row*(NODE_HEIGHT+72)}}
  anchored[node.id]=p
 }
 return anchored
}
// Cards share a logical cell center so focus, dragging and saved positions stay
// stable while the main Agent and supporting records use different visual sizes.
export function routeNodeFrame(kind:string|undefined,position:Point,supporting=false){
 const width=kind==='agent'?288:kind==='skill'?216:supporting?232:NODE_WIDTH
 const height=kind==='agent'?160:kind==='skill'||supporting?112:NODE_HEIGHT
 return{x:position.x+(NODE_WIDTH-width)/2,y:position.y+(NODE_HEIGHT-height)/2,width,height}
}

// Choose the port from each card's actual frame, including manually moved cards.
export function routeEdgePath(a:Point&{width?:number;height?:number},b:Point&{width?:number;height?:number}){
 const aw=a.width??NODE_WIDTH,ah=a.height??NODE_HEIGHT,bw=b.width??NODE_WIDTH,bh=b.height??NODE_HEIGHT
 const dx=b.x+bw/2-a.x-aw/2,dy=b.y+bh/2-a.y-ah/2
 const horizontal=Math.abs(dx)/Math.max(aw,bw)>=Math.abs(dy)/Math.max(ah,bh)
 const direction=(horizontal?dx:dy)>=0?1:-1,bend=Math.max(48,Math.min(180,Math.hypot(dx,dy)*.35))
 const x1=a.x+aw/2+(horizontal?direction*aw/2:0),y1=a.y+ah/2+(horizontal?0:direction*ah/2)
 const x2=b.x+bw/2-(horizontal?direction*bw/2:0),y2=b.y+bh/2-(horizontal?0:direction*bh/2)
 return `M${x1},${y1} C${x1+(horizontal?direction*bend:0)},${y1+(horizontal?0:direction*bend)} ${x2-(horizontal?direction*bend:0)},${y2-(horizontal?0:direction*bend)} ${x2},${y2}`
}

export function routeBounds(positions:Record<string,Point>){
 const points=Object.values(positions)
 if(!points.length)return{x:0,y:0,width:NODE_WIDTH,height:NODE_HEIGHT}
 const x=Math.min(...points.map(p=>p.x)),y=Math.min(...points.map(p=>p.y))
 return{x,y,width:Math.max(...points.map(p=>p.x))+NODE_WIDTH-x,height:Math.max(...points.map(p=>p.y))+NODE_HEIGHT-y}
}
export function fitRoute(positions:Record<string,Point>,width:number,height:number,lead?:Point):Camera{
 const bounds=routeBounds(positions)
 if(lead){
  const cx=lead.x+NODE_WIDTH/2,cy=lead.y+NODE_HEIGHT/2
  const spanX=2*Math.max(cx-bounds.x,bounds.x+bounds.width-cx),spanY=2*Math.max(cy-bounds.y,bounds.y+bounds.height-cy)
  const zoom=clampZoom(Math.min(1,(width-80)/spanX,(height-130)/spanY))
  return{x:width/2-cx*zoom,y:height/2-cy*zoom,zoom}
 }
 const zoom=clampZoom(Math.min(1,(width-80)/bounds.width,(height-130)/bounds.height))
 return{x:(width-bounds.width*zoom)/2-bounds.x*zoom,y:(height-bounds.height*zoom)/2-bounds.y*zoom,zoom}
}
export function initialRoute(positions:Record<string,Point>,nodes:LayoutNode[],width:number,height:number):Camera{
 const lead=nodes.find(n=>n.kind==='agent'),full=fitRoute(positions,width,height,lead?positions[lead.id]:undefined)
 if(full.zoom>=.65||!nodes.length)return full
 // Long execution chains remain readable on first visit. The fit control and
 // minimap expose the complete route without making every card microscopic.
 const active=nodes.find(n=>n.kind==='agent'&&n.status==='running')||nodes.find(n=>n.kind==='agent')||nodes.find(n=>n.status==='running')||nodes.find(n=>n.status==='pending'),target=positions[(active||nodes[0]).id],zoom=.85
 const bounds=routeBounds(positions)
 return{zoom,x:(active||width<650?width/2:48+NODE_WIDTH*zoom/2)-(target.x+NODE_WIDTH/2)*zoom,y:height/2-(active?target.y+NODE_HEIGHT/2:bounds.y+bounds.height/2)*zoom}
}
export function zoomAt(view:Camera,zoom:number,anchor:Point):Camera{
 zoom=clampZoom(zoom)
 return{x:anchor.x-(anchor.x-view.x)*zoom/view.zoom,y:anchor.y-(anchor.y-view.y)*zoom/view.zoom,zoom}
}
