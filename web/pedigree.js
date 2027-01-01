'use strict';

const pedigree=(()=>{
 const CARD_W=224,CARD_H=100,COL_GAP=38,ROW_GAP=86,MARGIN=60;
 let selectedUp=3,selectedDown=2,highlightPath=false,cleanup=null;

 // A layered DAG, not a binary tree. A dog has one node regardless of how
 // many paths reach it. Longest in-view paths determine vertical placement
 // so all parent-to-child arrows point down, even with pedigree collapse.
 function layoutGraph(data){
  const nodes=new Map(data.nodes.map(n=>[n.id,{...n,rank:n.ancestor_depth?-n.ancestor_depth:n.offspring_depth||0}]));
  const root=nodes.get(data.root_id);
  if(!root)throw Error('Selected dog is missing from this pedigree.');
  const edges=data.edges.filter(e=>nodes.has(e.parent_id)&&nodes.has(e.child_id));
  const outgoing=new Map(),incoming=new Map(),degree=new Map();
  for(const n of nodes.values()){outgoing.set(n.id,[]);incoming.set(n.id,[]);degree.set(n.id,0)}
  for(const e of edges){outgoing.get(e.parent_id).push(e.child_id);incoming.get(e.child_id).push(e.parent_id);degree.set(e.child_id,degree.get(e.child_id)+1)}
  const order=[...nodes.keys()].filter(id=>degree.get(id)===0);
  for(let i=0;i<order.length;i++){for(const child of outgoing.get(order[i])){degree.set(child,degree.get(child)-1);if(degree.get(child)===0)order.push(child)}}
  if(order.length!==nodes.size)throw Error('A circular parent relationship prevents drawing this pedigree. Review the conflicting pedigree data.');
  root.rank=0;
  for(let i=order.length-1;i>=0;i--){
   const child=nodes.get(order[i]);
   if(child.id===root.id||child.ancestor_depth){
    for(const id of incoming.get(child.id)){const p=nodes.get(id);if(p.ancestor_depth)p.rank=Math.min(p.rank,child.rank-1)}
   }
  }
  for(const id of order){
   const parent=nodes.get(id);
   if(parent.id===root.id||parent.offspring_depth){
    for(const childID of outgoing.get(id)){const c=nodes.get(childID);if(c.offspring_depth)c.rank=Math.max(c.rank,parent.rank+1)}
   }
  }
  const layers=new Map();
  for(const n of nodes.values()){
   if(!layers.has(n.rank))layers.set(n.rank,[]);
   layers.get(n.rank).push(n);
  }
  const ranks=[...layers.keys()].sort((a,b)=>a-b);
  for(const layer of layers.values())layer.sort((a,b)=>a.name.localeCompare(b.name)||a.id-b.id);
  // A pair of barycentric sweeps keeps related dogs closer and reduces
  // edge crossings while retaining deterministic positions.
  const positions=new Map();
  function update(layer){layer.forEach((n,i)=>positions.set(n.id,(i+.5)/layer.length))}
  for(const layer of layers.values())update(layer);
  function sweep(keys,neighbors){
   for(const rank of keys){
    const layer=layers.get(rank);
    const scores=new Map(layer.map(n=>{
     const adj=neighbors.get(n.id).map(id=>positions.get(id));
     return [n.id,adj.length?adj.reduce((a,b)=>a+b,0)/adj.length:positions.get(n.id)];
    }));
    layer.sort((a,b)=>scores.get(a.id)-scores.get(b.id)||positions.get(a.id)-positions.get(b.id)||a.id-b.id);
    update(layer);
   }
  }
  for(let i=0;i<2;i++){sweep(ranks,incoming);sweep([...ranks].reverse(),outgoing)}
  const maxColumns=Math.max(...[...layers.values()].map(l=>l.length));
  const width=maxColumns*CARD_W+(maxColumns-1)*COL_GAP+MARGIN*2;
  const minRank=ranks[0],maxRank=ranks.at(-1),height=(maxRank-minRank)*(CARD_H+ROW_GAP)+CARD_H+MARGIN*2;
  for(const [rank,layer] of layers){
   const layerWidth=layer.length*CARD_W+(layer.length-1)*COL_GAP;
   const start=(width-layerWidth)/2;
   layer.forEach((n,i)=>{n.x=start+i*(CARD_W+COL_GAP);n.y=MARGIN+(rank-minRank)*(CARD_H+ROW_GAP)});
  }
  // Use the same smooth, downward-pointing cubic Bézier for every edge.
  // Multi-generation connections may pass behind intermediate dog cards;
  // the edge canvas is deliberately layered below the interactive cards.
  const paths=edges.map(e=>{
   const p=nodes.get(e.parent_id),c=nodes.get(e.child_id);
   const from={x:p.x+CARD_W/2,y:p.y+CARD_H};
   const to={x:c.x+CARD_W/2+(e.role==='sire'?-27:27),y:c.y};
   const middle=(from.y+to.y)/2;
   const control1={x:from.x,y:middle},control2={x:to.x,y:middle};
   return {...e,from,to,control1,control2,multiGeneration:c.rank-p.rank>1};
  });
  return {nodes,root,paths,width,height};
 }

 // Dash length is measured in screen pixels (with the same low-zoom
 // clamp as line widths). Parent role determines colour, not line style.
 function edgeDash(e,scale=1){
  const zoom=Math.max(scale,.30);
  return e.multiGeneration?[8/zoom,5/zoom]:[];
 }

 // Treat pedigree links as undirected for highlighting: a connecting
 // route may go up through a common ancestor or down through a shared
 // descendant. Find the biconnected components (single bridges included).
 // Their vertex/component incidence graph is a forest. Exactly the
 // components on the route between two dogs can contribute edges to a
 // simple path between them; hanging branches and cycles cannot.
 const pathForests=new WeakMap();
 function pathForest(graph){
  if(pathForests.has(graph))return pathForests.get(graph);
  const links=new Map(),forest=new Map();
  for(const id of graph.nodes.keys()){links.set(id,[]);forest.set(id,[])}
  for(const e of graph.paths){
   links.get(e.parent_id).push([e.child_id,e]);
   links.get(e.child_id).push([e.parent_id,e]);
  }
  const discovered=new Map(),low=new Map(),stack=[];
  let time=0;
  function component(last){
   const edges=[],members=new Set();
   let e;
   do {
    e=stack.pop();edges.push(e);members.add(e.parent_id);members.add(e.child_id);
   }while(e!==last);
   const block={edges,members};
   forest.set(block,[...members]);
   for(const id of members)forest.get(id).push(block);
  }
  function visit(id,parentEdge){
   discovered.set(id,++time);low.set(id,time);
   for(const [next,e] of links.get(id)){
    if(e===parentEdge)continue;
    if(!discovered.has(next)){
     stack.push(e);visit(next,e);
     low.set(id,Math.min(low.get(id),low.get(next)));
     if(low.get(next)>=discovered.get(id))component(e);
    }else if(discovered.get(next)<discovered.get(id)){
     stack.push(e);low.set(id,Math.min(low.get(id),discovered.get(next)));
    }
   }
  }
  // The graph is immutable for one render; index only the component
  // containing the selected dog and cache its rooted incidence tree.
  const root=graph.root.id;
  visit(root,null);
  const previous=new Map([[root,null]]),queue=[root];
  for(let i=0;i<queue.length;i++){
   for(const next of forest.get(queue[i])){
    if(!previous.has(next)){previous.set(next,queue[i]);queue.push(next)}
   }
  }
  pathForests.set(graph,previous);
  return previous;
 }

 function highlightGraph(graph,id,pathMode=false){
  const nodes=new Set(),edges=new Set();
  if(id===null||!graph.nodes.has(id))return {nodes,edges};
  nodes.add(id);
  if(!pathMode){
   for(const e of graph.paths)if(e.parent_id===id||e.child_id===id){
    edges.add(e);nodes.add(e.parent_id);nodes.add(e.child_id);
   }
   return {nodes,edges};
  }
  if(id===graph.root.id)return {nodes,edges};
  const previous=pathForest(graph);
  if(!previous.has(id))return {nodes,edges};
  // Walk the unique component-tree route and include all edges in its
  // blocks. This is the union of ALL simple paths, not just shortest
  // paths, in linear time rather than enumerating paths exponentially.
  for(let dog=id;dog!==graph.root.id;){
   const block=previous.get(dog);
   for(const e of block.edges)edges.add(e);
   for(const member of block.members)nodes.add(member);
   dog=previous.get(block);
  }
  return {nodes,edges};
 }

 function parse(hash){
  const [route,query='']=hash.split('?');
  const raw=route.split('/')[1]||'',id=Number(raw);
  const params=new URLSearchParams(query);
  function depth(key,fallback){
   const value=params.get(key);
   if(value===null||!/^[0-9]+$/.test(value))return fallback;
   const n=Number(value);
   return Number.isInteger(n)&&n>=0&&n<=100?n:fallback;
  }
  return {id:/^[1-9][0-9]*$/.test(raw)&&Number.isSafeInteger(id)?id:0,up:depth('up',selectedUp),down:depth('down',selectedDown)};
 }
 function href(id,up=selectedUp,down=selectedDown){
  return '#pedigree/'+Number(id)+'?up='+Number(up)+'&down='+Number(down);
 }
 function page(hash){
  const p=parse(hash);
  if(!p.id)return pageHead('Pedigree visualization','Choose an indexed dog to explore its ancestors and offspring.')+
   '<div class="panel"><form id="pedigree-search-form" class="toolbar"><input id="pedigree-search" type="search" aria-label="Search dogs" placeholder="Search name or registration number"><button class="secondary" type="submit">Search</button></form><div id="pedigree-dogs"></div></div>';
  return pageHead('Pedigree visualization','Explore the indexed family graph. Each dog appears only once.','<a class="secondary" href="#pedigree">Choose another dog</a>')+
   '<div class="panel pedigree-panel"><form id="pedigree-generation-form" class="pedigree-generation-form"><div><label for="pedigree-up">Ancestor generations ↑</label><input id="pedigree-up" type="number" min="0" max="100" step="1" required value="'+p.up+'"></div><div><label for="pedigree-down">Offspring generations ↓</label><input id="pedigree-down" type="number" min="0" max="100" step="1" required value="'+p.down+'"></div><button class="primary" type="submit">Update pedigree</button></form>'+
   '<div id="pedigree-summary" class="pedigree-summary"></div><div id="pedigree-graph-result">'+empty('Loading pedigree…')+'</div></div>';
 }

 function makeEl(tag,cls,text){
  const e=document.createElement(tag);if(cls)e.className=cls;if(text!==undefined)e.textContent=text;return e;
 }

 function drawGraph(container,data,p){
  const graph=layoutGraph(data),root=graph.root;
  const controls=makeEl('div','pedigree-controls');
  const legend=makeEl('div','pedigree-legend');
  for(const [cls,label] of [['sire','Sire → offspring'],['dam','Dam → offspring'],['multi-generation','Spans generations'],['selected','Selected dog']]){
   const item=makeEl('span','pedigree-legend-item');item.append(makeEl('i',cls),document.createTextNode(label));legend.append(item);
  }
  const tools=makeEl('div','actions');
  const highlightOption=makeEl('label','check');
  const highlightInput=makeEl('input');highlightInput.type='checkbox';highlightInput.id='pedigree-highlight-path';highlightInput.checked=highlightPath;
  highlightOption.append(highlightInput,document.createTextNode('Highlight all paths to selected dog'));
  tools.append(highlightOption);
  const zoomLabel=makeEl('span','help');
  const button=(label,action)=>{const b=makeEl('button','secondary',label);b.type='button';b.addEventListener('click',action);tools.append(b);return b};
  controls.append(legend,tools);
  const frame=makeEl('div','pedigree-frame');
  const canvas=makeEl('canvas','pedigree-edges');canvas.setAttribute('aria-hidden','true');
  const viewport=makeEl('div','pedigree-viewport');viewport.tabIndex=0;
  viewport.setAttribute('aria-label','Scrollable pedigree graph. Use the arrow keys to scroll.');
  const stage=makeEl('div','pedigree-stage');
  const layer=makeEl('div','pedigree-layer');
  layer.style.width=graph.width+'px';layer.style.height=graph.height+'px';
  stage.append(layer);viewport.append(stage);frame.append(canvas,viewport);
  const cards=new Map();
  let active=null,scale=1,raf=0,stopped=false,drag=null,originX=0,originY=0;
  let highlightedEdges=new Set();
  let fullscreen=false,pageScroll=null,inertElements=[];
  function alignStage(){
   originX=Math.max(0,Math.floor((viewport.clientWidth-Math.ceil(graph.width*scale))/2));
   originY=Math.max(0,Math.floor((viewport.clientHeight-Math.ceil(graph.height*scale))/2));
   stage.style.marginLeft=originX+'px';stage.style.marginTop=originY+'px';
  }
  function paint(){
   raf=0;if(stopped)return;
   const w=viewport.clientWidth,h=viewport.clientHeight,dpr=Math.min(window.devicePixelRatio||1,2);
   if(!w||!h)return;
   const cw=Math.round(w*dpr),ch=Math.round(h*dpr);
   if(canvas.width!==cw||canvas.height!==ch){canvas.width=cw;canvas.height=ch;canvas.style.width=w+'px';canvas.style.height=h+'px'}
   const ctx=canvas.getContext('2d');if(!ctx)return;
   ctx.setTransform(dpr,0,0,dpr,0,0);ctx.clearRect(0,0,w,h);
   alignStage();ctx.translate(originX-viewport.scrollLeft,originY-viewport.scrollTop);ctx.scale(scale,scale);
   // Draw ordinary edges first and highlighted edges last.
   function edge(e,highlight){
    const relevant=active===null||highlight;
    ctx.globalAlpha=relevant?1:.13;
    ctx.strokeStyle=e.role==='sire'?'#47799c':'#a85632';ctx.fillStyle=ctx.strokeStyle;
    ctx.lineWidth=(highlight?3:1.75)/Math.max(scale,.30);ctx.setLineDash(edgeDash(e,scale));
    ctx.beginPath();ctx.moveTo(e.from.x,e.from.y);
    ctx.bezierCurveTo(e.control1.x,e.control1.y,e.control2.x,e.control2.y,e.to.x,e.to.y);
    ctx.stroke();ctx.setLineDash([]);
    const arrow=8/Math.max(scale,.5);ctx.beginPath();ctx.moveTo(e.to.x,e.to.y);ctx.lineTo(e.to.x-arrow*.65,e.to.y-arrow);ctx.lineTo(e.to.x+arrow*.65,e.to.y-arrow);ctx.closePath();ctx.fill();
   }
   for(const e of graph.paths)if(!highlightedEdges.has(e))edge(e,false);
   for(const e of highlightedEdges)edge(e,true);
   ctx.globalAlpha=1;
  }
  function schedule(){if(!stopped&&!raf)raf=window.requestAnimationFrame(paint)}
  function highlight(id){
   active=id;
   const related=highlightGraph(graph,id,highlightPath);
   highlightedEdges=related.edges;
   for(const [key,card] of cards)card.classList.toggle('pedigree-dimmed',id!==null&&!related.nodes.has(key));
   schedule();
  }
  highlightInput.addEventListener('change',()=>{highlightPath=highlightInput.checked;highlight(active)});
  for(const n of graph.nodes.values()){
   const isRoot=n.id===root.id,card=makeEl('div','pedigree-node'+(isRoot?' selected':''));
   card.style.left=n.x+'px';card.style.top=n.y+'px';card.style.width=CARD_W+'px';card.style.height=CARD_H+'px';
   const label=isRoot?'Selected dog':n.ancestor_depth?'Ancestor · '+n.ancestor_depth+' gen.':'Offspring · '+n.offspring_depth+' gen.';
   const name=makeEl('a','pedigree-name',n.name);
   name.href='#dog/'+Number(n.id);name.title=n.name+' — open dog details';
   const meta=makeEl('div','pedigree-meta',(n.sex==='M'?'Male':n.sex==='F'?'Female':'Unknown sex')+' · '+(n.dob||'Unknown birth date'));
   const top=makeEl('div','pedigree-node-top');top.append(makeEl('span','',label));
   if(!isRoot){const focus=makeEl('a','pedigree-recenter','◎');focus.href=href(n.id,p.up,p.down);focus.title='Center pedigree on '+n.name;focus.setAttribute('aria-label',focus.title);top.append(focus)}
   card.append(top,name,meta);
   card.addEventListener('pointerenter',()=>highlight(n.id));card.addEventListener('pointerleave',()=>{if(!card.contains(document.activeElement))highlight(null)});
   card.addEventListener('focusin',()=>highlight(n.id));card.addEventListener('focusout',ev=>{if(!card.contains(ev.relatedTarget))highlight(null)});
   layer.append(card);cards.set(n.id,card);
  }
  function setZoom(value,center){
   const old=scale;
   const focus=center||{x:(viewport.scrollLeft+viewport.clientWidth/2-originX)/old,y:(viewport.scrollTop+viewport.clientHeight/2-originY)/old};
   scale=Math.max(.005,Math.min(2,value));
   stage.style.width=Math.ceil(graph.width*scale)+'px';stage.style.height=Math.ceil(graph.height*scale)+'px';
   layer.style.transform='scale('+scale+')';alignStage();
   zoomLabel.textContent=Math.round(scale*1000)/10+'%';
   viewport.scrollLeft=focus.x*scale+originX-viewport.clientWidth/2;viewport.scrollTop=focus.y*scale+originY-viewport.clientHeight/2;
   schedule();
  }
  function fit(){
   setZoom(Math.min(1,(viewport.clientWidth-12)/graph.width,(viewport.clientHeight-12)/graph.height),{x:graph.width/2,y:graph.height/2});
  }
  function centerRoot(){setZoom(1,{x:root.x+CARD_W/2,y:root.y+CARD_H/2})}
  button('−',()=>setZoom(scale/1.25)).setAttribute('aria-label','Zoom out');tools.append(zoomLabel);
  button('+',()=>setZoom(scale*1.25)).setAttribute('aria-label','Zoom in');
  button('Fit all',fit);button('Center dog',centerRoot);
  const fullscreenButton=makeEl('button','secondary pedigree-fullscreen-button');
  fullscreenButton.type='button';
  const ns='http://www.w3.org/2000/svg',icon=document.createElementNS(ns,'svg'),iconPath=document.createElementNS(ns,'path');
  icon.setAttribute('viewBox','0 0 24 24');icon.setAttribute('width','22');icon.setAttribute('height','22');
  icon.setAttribute('fill','none');icon.setAttribute('stroke','currentColor');icon.setAttribute('stroke-width','2');
  icon.setAttribute('stroke-linecap','round');icon.setAttribute('stroke-linejoin','round');icon.setAttribute('aria-hidden','true');
  icon.append(iconPath);fullscreenButton.append(icon);frame.append(fullscreenButton);
  function updateFullscreenButton(){
   const label=fullscreen?'Exit full screen':'Enter full screen';
   fullscreenButton.title=label;fullscreenButton.setAttribute('aria-label',label);
   fullscreenButton.setAttribute('aria-pressed',String(fullscreen));
   iconPath.setAttribute('d',fullscreen?'M3 9h6V3 M21 9h-6V3 M3 15h6v6 M21 15h-6v6':'M9 3H3v6 M15 3h6v6 M3 15v6h6 M21 15v6h-6');
  }
  function toggleFullscreen(value){
   if(fullscreen===value)return;
   // Keep the graph's current zoom and logical center, not its old pixel
   // scroll offsets, when the viewport changes dimensions.
   const focus={x:(viewport.scrollLeft+viewport.clientWidth/2-originX)/scale,y:(viewport.scrollTop+viewport.clientHeight/2-originY)/scale};
   fullscreen=value;
   if(fullscreen){
    pageScroll={x:window.scrollX,y:window.scrollY};
    // Keep keyboard focus inside the expanded visualization. Only inert
    // siblings of its ancestor chain, never the graph or its parents.
    for(let child=container;child.parentElement;child=child.parentElement){
     for(const sibling of child.parentElement.children){
      if(sibling!==child&&!sibling.inert){sibling.inert=true;inertElements.push(sibling)}
     }
     if(child.parentElement===document.body)break;
    }
   }else{
    for(const element of inertElements)element.inert=false;
    inertElements=[];
   }
   container.classList.toggle('pedigree-fullscreen',fullscreen);
   document.body.classList.toggle('pedigree-fullscreen-active',fullscreen);
   updateFullscreenButton();
   setZoom(scale,focus);
   if(!fullscreen&&pageScroll){window.scrollTo(pageScroll.x,pageScroll.y);pageScroll=null}
  }
  function onFullscreenKey(event){
   if(fullscreen&&event.key==='Escape'){event.preventDefault();toggleFullscreen(false);fullscreenButton.focus({preventScroll:true})}
  }
  updateFullscreenButton();
  fullscreenButton.addEventListener('click',()=>toggleFullscreen(!fullscreen));
  document.addEventListener('keydown',onFullscreenKey);
  viewport.addEventListener('scroll',schedule,{passive:true});
  // Mouse drag pans the background; touch users can scroll natively.
  viewport.addEventListener('pointerdown',ev=>{
   if(ev.pointerType!=='mouse'||ev.button!==0||ev.target.closest('.pedigree-node'))return;
   drag={x:ev.clientX,y:ev.clientY,left:viewport.scrollLeft,top:viewport.scrollTop};
   viewport.setPointerCapture(ev.pointerId);viewport.classList.add('dragging');ev.preventDefault();
  });
  viewport.addEventListener('pointermove',ev=>{if(drag){viewport.scrollLeft=drag.left+drag.x-ev.clientX;viewport.scrollTop=drag.top+drag.y-ev.clientY}});
  for(const event of ['pointerup','pointercancel','lostpointercapture'])viewport.addEventListener(event,()=>{drag=null;viewport.classList.remove('dragging')});
  container.replaceChildren(controls,frame,makeEl('p','help','Scroll or drag the background to pan. Select a dog name for details; use ◎ to center the graph on that dog. Hover or focus a dog to highlight its direct connections, or enable path highlighting to trace every connecting route, even through shared ancestors or descendants. Use the bottom-right button to expand or restore the visualization.'));
  const observer=new ResizeObserver(schedule);observer.observe(viewport);
  const initial=Math.min(1,(viewport.clientWidth-12)/graph.width,(viewport.clientHeight-12)/graph.height);
  if(initial>=.65)fit();else setZoom(.85,{x:root.x+CARD_W/2,y:root.y+CARD_H/2});
  return ()=>{
   if(fullscreen)toggleFullscreen(false);
   document.removeEventListener('keydown',onFullscreenKey);
   stopped=true;observer.disconnect();if(raf)window.cancelAnimationFrame(raf);
  };
 }

 async function mount(hash,token){
  const p=parse(hash);
  if(!p.id){
   const form=$('#pedigree-search-form'),field=$('#pedigree-search'),results=$('#pedigree-dogs');
   let request=0;
   async function load(pageNumber){
    const seq=++request;
    try{
     const q=new URLSearchParams({q:field.value,page:String(pageNumber),page_size:'25'});
     const result=await api('dogs?'+q);if(token!==viewToken||seq!==request)return;
     results.replaceChildren();
     const listing=makeEl('div','pedigree-picker');
     for(const d of result.items){
      const a=makeEl('a','pedigree-picker-item');a.href=href(d.id);
      a.append(makeEl('strong','',d.name),makeEl('small','help',(d.dob||'Unknown birth date')+' · '+(d.sex==='M'?'Male':d.sex==='F'?'Female':'Unknown sex')));listing.append(a);
     }
     if(!result.items.length)listing.append(makeEl('p','empty','No matching dogs.'));
     const pager=makeEl('div','pagination'),count=makeEl('span','',result.total+' matching dogs · Page '+result.page+' of '+result.total_pages),actions=makeEl('div','actions');
     for(const [label,n,disabled] of [['Previous',result.page-1,result.page<=1],['Next',result.page+1,result.page>=result.total_pages]]){
      const b=makeEl('button','secondary',label);b.type='button';b.disabled=disabled;b.addEventListener('click',()=>load(n));actions.append(b);
     }
     pager.append(count,actions);results.append(listing,pager);
    }catch(e){if(token===viewToken&&seq===request)results.textContent=e.message}
   }
   form.addEventListener('submit',ev=>{ev.preventDefault();load(1)});await load(1);return;
  }
  selectedUp=p.up;selectedDown=p.down;
  $('#pedigree-generation-form').addEventListener('submit',ev=>{
   ev.preventDefault();
   const up=Number($('#pedigree-up').value),down=Number($('#pedigree-down').value);
   if(!Number.isInteger(up)||up<0||up>100||!Number.isInteger(down)||down<0||down>100)return;
   selectedUp=up;selectedDown=down;
   const target=href(p.id,up,down);
   if(location.hash===target)render();else location.hash=target;
  });
  try{
   const data=await api('dogs/'+p.id+'/pedigree?up='+p.up+'&down='+p.down);
   if(token!==viewToken)return;
   const root=data.nodes.find(n=>n.id===data.root_id),summary=$('#pedigree-summary');
   const d=makeEl('a','link',root.name);d.href='#dog/'+Number(root.id);
   summary.append(d,makeEl('span','help',data.nodes.length+' unique dogs · '+data.edges.length+' parent-child connections · '+data.nodes.filter(n=>n.ancestor_depth).length+' ancestors · '+data.nodes.filter(n=>n.offspring_depth).length+' offspring'));
   cleanup=drawGraph($('#pedigree-graph-result'),data,p);
  }catch(e){if(token===viewToken)$('#pedigree-graph-result').textContent=e.message}
 }
 function dispose(){if(cleanup){cleanup();cleanup=null}}
 return {layoutGraph,edgeDash,highlightGraph,page,mount,dispose,href};
})();
