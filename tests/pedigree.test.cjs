const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const test = require('node:test');
const src = fs.readFileSync(path.join(__dirname,'../web/pedigree.js'),'utf8');
const context = vm.createContext({URLSearchParams});
vm.runInContext(src,context);
const layout = vm.runInContext('pedigree.layoutGraph',context);
const dash = vm.runInContext('pedigree.edgeDash',context);
const highlight = vm.runInContext('pedigree.highlightGraph',context);
const fixture = {
  root_id:1,
  nodes:[
    {id:1,name:'Selected'},
    {id:2,name:'Sire',ancestor_depth:1},
    {id:3,name:'Dam',ancestor_depth:1},
    {id:4,name:'Shared',ancestor_depth:2},
    {id:5,name:'Granddam',ancestor_depth:2},
    {id:6,name:'Granddam',ancestor_depth:2},
    {id:7,name:'Son',offspring_depth:1},
    {id:8,name:'Daughter',offspring_depth:1},
    {id:9,name:'Shared descendant',offspring_depth:2},
    {id:10,name:'Grandchild',offspring_depth:2},
  ],
  edges:[[2,1,'sire'],[3,1,'dam'],[2,3,'sire'],[5,3,'dam'],[4,2,'sire'],[6,2,'dam'],[4,5,'sire'],[1,7,'sire'],[1,8,'sire'],[7,9,'sire'],[8,9,'dam'],[7,10,'sire']].map(([parent_id,child_id,role])=>({parent_id,child_id,role}))
};
test('shared dogs appear exactly once and every connection points down',()=>{
  const graph=layout(fixture);
  assert.equal(graph.nodes.size,10);
  assert.equal(graph.paths.length,12);
  assert.equal(graph.root.rank,0);
  assert.equal(graph.nodes.get(2).rank,-2);
  assert.equal(graph.nodes.get(4).rank,-3);
  assert.ok(graph.paths.some(e=>graph.nodes.get(e.child_id).rank-graph.nodes.get(e.parent_id).rank>1));
  assert.ok(graph.paths.some(e=>graph.nodes.get(e.child_id).rank-graph.nodes.get(e.parent_id).rank===1));
  for(const e of graph.paths){
    assert.ok(graph.nodes.get(e.parent_id).rank<graph.nodes.get(e.child_id).rank);
    assert.ok(e.from.y<e.to.y);
    assert.equal(e.multiGeneration,graph.nodes.get(e.child_id).rank-graph.nodes.get(e.parent_id).rank>1);
    // Both adjacent and multi-generation links share the same Bézier
    // geometry, with vertical tangents and no orthogonal detours.
    assert.equal(e.control1.x,e.from.x);
    assert.equal(e.control2.x,e.to.x);
    assert.equal(e.control1.y,(e.from.y+e.to.y)/2);
    assert.equal(e.control2.y,e.control1.y);
    assert.equal(e.turns,undefined);
  }
  for(const n of graph.nodes.values()){
    assert.ok(n.x>=0&&n.y>=0&&n.x+224<=graph.width&&n.y+100<=graph.height);
    for(const other of graph.nodes.values()){
      if(n.id!==other.id&&n.rank===other.rank)assert.ok(Math.abs(n.x-other.x)>=224);
    }
  }
});
test('single dog fits without phantom relatives',()=>{
  const graph=layout({root_id:1,nodes:[{id:1,name:'Only dog'}],edges:[]});
  assert.equal(graph.nodes.size,1);
  assert.equal(graph.paths.length,0);
  assert.equal(graph.root.rank,0);
});
test('cycles fail clearly rather than repeating dogs',()=>{
  assert.throws(()=>layout({...fixture,edges:[...fixture.edges,{parent_id:1,child_id:2,role:'sire'}]}),/circular parent relationship/);
});
test('generation selections are included in re-centered links',()=>{
  assert.equal(vm.runInContext('pedigree.href(14,0,9)',context),'#pedigree/14?up=0&down=9');
});

function assertHighlight(graph,id,pathMode,expectedNodes,expectedEdges){
  const result=highlight(graph,id,pathMode);
  assert.deepEqual([...result.nodes].sort((a,b)=>a-b),expectedNodes);
  assert.deepEqual([...result.edges].map(e=>[e.parent_id,e.child_id].join('>')).sort(),expectedEdges.sort());
}
test('default highlight includes only direct parents and children',()=>{
  const graph=layout(fixture);
  assertHighlight(graph,4,false,[2,4,5],['4>2','4>5']);
  assertHighlight(graph,7,false,[1,7,9,10],['1>7','7>9','7>10']);
});
test('ancestor path highlight includes every lineage, excluding side branches',()=>{
  const graph=layout(fixture);
  assertHighlight(graph,4,true,[1,2,3,4,5],['4>2','4>5','2>1','2>3','5>3','3>1']);
  // A direct parent can also be an ancestor via a longer directed route.
  assertHighlight(graph,2,true,[1,2,3],['2>1','2>3','3>1']);
  assertHighlight(graph,3,true,[1,3],['3>1']);
});
test('descendant path highlight includes every lineage, excluding side branches',()=>{
  const graph=layout(fixture);
  assertHighlight(graph,9,true,[1,7,8,9],['1>7','1>8','7>9','8>9']);
  assertHighlight(graph,7,true,[1,7],['1>7']);
});
test('routes must not reverse direction or bypass the selected dog',()=>{
  const graph=layout({...fixture,edges:[...fixture.edges,{parent_id:2,child_id:7,role:'sire'}]});
  assertHighlight(graph,4,true,[1,2,3,4,5],['4>2','4>5','2>1','2>3','5>3','3>1']);
  assertHighlight(graph,9,true,[1,7,8,9],['1>7','1>8','7>9','8>9']);
  assertHighlight(graph,3,true,[1,3],['3>1']);
  assertHighlight(graph,7,true,[1,7],['1>7']);
});
test('descendant with a direct link and a longer lineage highlights both',()=>{
  const graph=layout({...fixture,edges:[...fixture.edges,{parent_id:1,child_id:9,role:'sire'}]});
  assertHighlight(graph,9,true,[1,7,8,9],['1>9','1>7','1>8','7>9','8>9']);
});
test('directed traversal matches exhaustive path searches on small DAGs',()=>{
  // All 1024 DAGs on five ordered vertices, including disconnected
  // dogs and relatives connected only by a change in direction.
  const ids=[1,2,3,4,5],possible=[];
  for(const a of ids)for(const b of ids)if(a<b)possible.push({parent_id:a,child_id:b,role:'sire'});
  for(let mask=0;mask<2**possible.length;mask++){
    const paths=possible.filter((_,i)=>mask&(1<<i));
    const graph={root:{id:3},nodes:new Map(ids.map(id=>[id,{id}])),paths};
    for(const id of ids){
      const expectedNodes=new Set([id]),expectedEdges=new Set();
      function walk(at,target,seen,connecting){
        if(at===target){
          for(const node of seen)expectedNodes.add(node);
          for(const edge of connecting)expectedEdges.add(edge);
          return;
        }
        for(const e of paths){
          if(e.parent_id===at)walk(e.child_id,target,[...seen,e.child_id],[...connecting,e]);
        }
      }
      walk(id,3,[id],[]);
      if(id!==3)walk(3,id,[3],[]);
      assertHighlight(graph,id,true,[...expectedNodes].sort((a,b)=>a-b),
        [...expectedEdges].map(e=>e.parent_id+'>'+e.child_id));
    }
  }
});
test('all paths remain bounded for the largest supported pedigree',()=>{
  const ids=Array.from({length:1500},(_,i)=>i+1);
  const graph={root:{id:1},nodes:new Map(ids.map(id=>[id,{id}])),
    paths:ids.slice(1).map(id=>({parent_id:id-1,child_id:id,role:'sire'}))};
  const result=highlight(graph,1500,true);
  assert.equal(result.nodes.size,1500);
  assert.equal(result.edges.size,1499);
});
test('path highlight handles the selected dog, disconnected dogs and clearing',()=>{
  const graph=layout({...fixture,nodes:[...fixture.nodes,{id:11,name:'Disconnected',ancestor_depth:1}]});
  assertHighlight(graph,1,true,[1],[]);
  assertHighlight(graph,11,true,[11],[]);
  assertHighlight(graph,null,true,[],[]);
  assertHighlight(graph,999,true,[],[]);
});

test('both parent roles are solid for adjacent rows and dashed across multiple generations',()=>{
  // The same collapsed DAG is tested with both possible parent roles
  // on the long direct link. Rank, not ancestry depth or sex, sets style.
  for(const role of ['sire','dam']){
    const graph=layout({
      root_id:1,
      nodes:[{id:1,name:'Selected'},{id:2,name:'Shared parent',ancestor_depth:1},{id:3,name:'Other parent',ancestor_depth:1}],
      edges:[{parent_id:2,child_id:1,role},{parent_id:2,child_id:3,role},{parent_id:3,child_id:1,role:role==='sire'?'dam':'sire'}]
    });
    const long=graph.paths.find(e=>e.parent_id===2&&e.child_id===1);
    const short=graph.paths.find(e=>e.parent_id===2&&e.child_id===3);
    assert.equal(long.multiGeneration,true);
    assert.equal(short.multiGeneration,false);
    assert.deepEqual(Array.from(dash(long)),[8,5]);
    assert.deepEqual(Array.from(dash(short)),[]);
    assert.deepEqual(Array.from(dash(long,2)),[4,2.5]);
    assert.deepEqual(Array.from(dash(short,.5)),[]);
  }
});
