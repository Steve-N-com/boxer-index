const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const test = require('node:test');

const source = fs.readFileSync(path.join(__dirname, '../web/app.js'), 'utf8');
// Run the actual application helpers, without the initial page load.
const script = source.replace(/\brender\(\);\s*$/, '');
function fixture(fetch, hash = '#dogs', confirm = () => true) {
  const elements = new Map([
    ['#dog-results', {innerHTML: ''}],
    ['#dog-search', {value: ''}],
    ['#notice', {}],
    ['#view', {innerHTML: ''}],
    ['#breadcrumb', {}],
    ['#review-count', {}],
  ]);
  const context = vm.createContext({
    fetch, URLSearchParams, URL, location: {search: '', hash},
    setTimeout: () => 0, clearTimeout: () => {},
    document: {
      querySelector: key => elements.get(key),
      querySelectorAll: () => [],
      addEventListener: () => {},
    },
    window: {addEventListener: () => {}, setInterval: () => {}, confirm},
  });
  vm.runInContext(script, context);
  return {elements, run: expr => vm.runInContext(expr, context)};
}
const response = data => ({ok: true, json: async () => data});
const page = (n, size, total, items = []) => ({
  page: n, page_size: size, total, total_pages: Math.max(1, Math.ceil(total / size)), items,
});

test('pagination shows the last partial page and disables only forward controls', () => {
  const {run} = fixture(() => { throw Error('unexpected network request'); });
  const html = run("pagination({page:8,page_size:50,total:357,total_pages:8},'dogs')");
  assert.match(html, /Showing 351–357 of 357/);
  assert.match(html, /data-page="9" disabled>Next/);
  assert.match(html, /data-page="7">Previous/);
  assert.match(html, /value="50" selected/);
  assert.match(html, /data-page-jump="dogs"/);
});

test('dog searches reset the page and earlier requests cannot overwrite newer results', async () => {
  const requests = [];
  const {run, elements} = fixture(url => new Promise(resolve => requests.push({url, resolve})));
  const old = run("dogList.page=8; loadDogs()");
  elements.get('#dog-search').value = 'Boxer & Co';
  const recent = run("searchDogs()");
  assert.match(requests[0].url, /page=8/);
  const params = new URL(requests[1].url, 'https://example.invalid').searchParams;
  assert.equal(params.get('page'), '1');
  assert.equal(params.get('q'), 'Boxer & Co');
  requests[1].resolve(response(page(1, 50, 1, [{id: 3, name: 'Latest dog'}])));
  await recent;
  requests[0].resolve(response(page(8, 50, 357, [{id: 4, name: 'Stale dog'}])));
  await old;
  assert.match(elements.get('#dog-results').innerHTML, /Latest dog/);
  assert.doesNotMatch(elements.get('#dog-results').innerHTML, /Stale dog/);
});

test('queue refresh retains page and adopts the server-clamped page', async () => {
  const requested = [];
  let queueResponse = page(7, 50, 357);
  const {run, elements} = fixture(async url => {
    if (url === '/api/status') return response({queued: 357, running: 0, failed: 0, conflicts: 0});
    requested.push(url);
    return response(queueResponse);
  }, '#jobs');
  await run("setListPage('jobs',7)");
  await run("render()");
  assert.ok(requested.every(url => url.includes('page=7&page_size=50')));
  queueResponse = page(1, 50, 0);
  await run("render()");
  assert.equal(run("queueList.page"), 1);
  assert.match(elements.get('#view').innerHTML, /0 results/);
  await run("render()");
  assert.match(requested.at(-1), /page=1&page_size=50/);
});

test('queue actions appear only for queued and paused tasks', () => {
  const {run} = fixture(() => { throw Error('unexpected request'); });
  const queued = run("jobActions({id:9,state:'queued',name:'Boxer & Co'})");
  assert.match(queued, /data-job-id="9" data-job-action="pause"/);
  assert.match(queued, /data-job-action="cancel"/);
  assert.doesNotMatch(queued, /data-job-action="resume"/);
  assert.match(queued, /Boxer &amp; Co/);
  const paused = run("jobActions({id:9,state:'paused',name:'Boxer'})");
  assert.match(paused, /data-job-action="resume"/);
  assert.match(paused, /data-job-action="cancel"/);
  for (const state of ['running', 'cancelled', 'failed', 'done']) {
    assert.equal(run("jobActions({id:9,state:'"+state+"'})"), '—');
  }
  assert.doesNotMatch(run("jobTable([{id:9,state:'queued'}])"), /data-job-action/);
  assert.match(run("jobTable([{id:9,state:'queued',root_id:5,root_name:'Root Boxer'}],true)"), /Root Boxer/);
});

test('queue actions use authenticated mutation and retain the page', async () => {
  const requests = [];
  let confirm = false;
  const {run, elements} = fixture(async (url, options) => {
    requests.push({url, options});
    if (url === '/api/status') return response({queued: 0, running: 0, paused: 1, cancelled: 0, failed: 0, conflicts: 0});
    if (options?.method === 'POST') return response({id: 42, state: 'paused'});
    return response(page(3, 50, 150));
  }, '#jobs', () => confirm);
  await run("queueList.page=3; changeJob({dataset:{jobId:'42',jobAction:'pause'}})");
  assert.equal(requests[0].url, '/api/jobs/42/action');
  assert.equal(requests[0].options.method, 'POST');
  assert.equal(requests[0].options.headers['X-Boxer-Request'], '1');
  assert.equal(requests[0].options.body, '{"action":"pause"}');
  assert.match(requests.at(-1).url, /page=3/);
  assert.match(elements.get('#notice').textContent, /paused/);
  const count = requests.length;
  await run("changeJob({dataset:{jobId:'42',jobAction:'cancel'}})");
  assert.equal(requests.length, count);
  confirm = true;
  await run("changeJob({dataset:{jobId:'42',jobAction:'cancel'}})");
  assert.equal(requests[count].options.body, '{"action":"cancel"}');
});

test('bulk queue controls use global counts and disable ineligible actions', () => {
  const {run} = fixture(() => { throw Error('unexpected network request'); });
  const queued = run("bulkJobActions({queued:350,paused:0})");
  assert.match(queued, /data-bulk-job-action="pause">Pause all/);
  assert.match(queued, /data-bulk-job-action="resume" disabled>Resume all/);
  assert.match(queued, /data-bulk-job-action="cancel">Cancel all/);
  const paused = run("bulkJobActions({queued:0,paused:350})");
  assert.match(paused, /data-bulk-job-action="pause" disabled/);
  assert.match(paused, /data-bulk-job-action="resume">Resume all/);
  assert.match(paused, /data-bulk-job-action="cancel">Cancel all/);
  const empty = run("bulkJobActions({queued:0,paused:0,running:1})");
  assert.equal((empty.match(/ disabled>/g)||[]).length, 3);
});

test('bulk changes submit one request regardless of page and confirm cancellation', async () => {
  const requests = [];
  let confirm = false;
  let affected = 257;
  const {run, elements} = fixture(async (url, options) => {
    requests.push({url, options});
    if (url === '/api/status') return response({queued: 0, paused: 257, running: 0, failed: 0, conflicts: 0});
    if (options?.method === 'POST') return response({affected, state: 'paused'});
    return response(page(6, 50, 350));
  }, '#jobs', () => confirm);
  await run("queueList.page=6; changeJob({dataset:{bulkJobAction:'pause'}})");
  assert.equal(requests[0].url, '/api/jobs/action');
  assert.equal(requests[0].options.body, '{"action":"pause"}');
  assert.equal(requests[0].options.headers['X-Boxer-Request'], '1');
  assert.equal(requests.filter(r => r.options?.method === 'POST').length, 1);
  assert.match(requests.at(-1).url, /page=6/);
  assert.match(elements.get('#notice').textContent, /Paused 257 tasks/);
  assert.match(elements.get('#view').innerHTML, /data-bulk-job-action="resume">Resume all/);
  const count = requests.length;
  await run("changeJob({dataset:{bulkJobAction:'cancel'}})");
  assert.equal(requests.length, count);
  confirm = true;
  await run("changeJob({dataset:{bulkJobAction:'cancel'}})");
  assert.equal(requests[count].url, '/api/jobs/action');
  assert.equal(requests[count].options.body, '{"action":"cancel"}');
  affected = 0;
  await run("changeJob({dataset:{bulkJobAction:'resume'}})");
  assert.equal(elements.get('#notice').textContent, 'No eligible tasks to resume.');
});

test('manual task list is paginated and never renders raw clipboard markup', async ()=>{
  const requested=[];
  const {run,elements}=fixture(async url=>{
    if(url==='/api/status')return response({manual_queries:75,conflicts:0});
    requested.push(url);
    return response(page(3,25,75,[{id:12,dog_id:8,name:'Example <Boxer>',source:'centrale-canine',direction:'down',state:'pending',reason:'HTTP 403'}]));
  },'#manual');
  await run("setListPage('manual',3,25)");
  assert.match(requested[0],/manual-queries\?page=3&page_size=25/);
  assert.match(elements.get('#view').innerHTML,/manual\/12/);
  assert.match(elements.get('#view').innerHTML,/Example &lt;Boxer&gt;/);
  // Verify the exact escaped cell for each spelling, rather than only
  // checking for the absence of one lowercase opening tag.
  for(const name of ['script','SCRIPT','sCrIpT']){
    const value='<'+name+'>bad</'+name+'>';
    const html=run("manualPreviewHTML({profiles:[{name:"+JSON.stringify(value)+",sire:{name:'Example Father'}}],children:[]})");
    assert.ok(html.includes('<td>&lt;'+name+'&gt;bad&lt;/'+name+'&gt;</td>'));
    assert.doesNotMatch(html,/<script\b/i);
    assert.match(html,/Example Father/);
  }
  assert.equal(run("manualLink('javascript:alert(1)')"),'');
});

test('manual full-page preview shows ancestor generations and escaped warnings',()=>{
  const {run}=fixture(async()=>response({}),'#manual');
  const html=run("manualPreviewHTML({profiles:[{name:'Root'}],ancestors:[{position:2,dog:{name:'Father'}},{position:4,dog:{name:'Grandfather'}}],warnings:['Incomplete <chart>']})");
  assert.match(html,/Ancestor · generation 1/);
  assert.match(html,/Ancestor · generation 2/);
  assert.match(html,/Father<\/td><td>Grandfather/);
  assert.match(html,/Incomplete &lt;chart&gt;/);
});

test('Centrale Canine manual query renders two independent optional paste fields',()=>{
 const {run}=fixture(async()=>response({}),'#manual/1');
 const html=run("manualDetailPage({task:{id:1,dog_id:8,source:'centrale-canine',state:'pending',direction:'up',links:[]},dog:{id:8,name:'Test Boxer',registrations:[]}})");
 assert.match(html,/id="manual-pedigree"/);
 assert.match(html,/id="manual-descendants"/);
 assert.match(html,/For foreign dogs without a published LOF number/);
 assert.doesNotMatch(html,/id="manual-mode"/);
 assert.doesNotMatch(html,/id="manual-pedigree"[^>]* required/);
 assert.doesNotMatch(html,/id="manual-descendants"[^>]* required/);
 const standalone=run("manualDetailPage({standalone:true,task:{source:'centrale-canine',state:'pending',links:[]},dog:{id:8,name:'Test Boxer',registrations:[]}})");
 assert.match(standalone,/id="manual-source"/);
 assert.match(standalone,/#dog\/8">Back to dog/);
 assert.doesNotMatch(standalone,/data-manual-dismiss/);
});

test('existing dog details expose standalone manual import',async()=>{
 const {run,elements}=fixture(async url=>{
  if(url==='/api/status')return response({conflicts:0});
  assert.equal(url,'/api/dogs/8');
  return response({dog:{id:8,name:'Test Boxer',registrations:[]},parents:{},children:[],observations:[],source_locations:[]});
 },'#dog/8');
 elements.set('#source-locations',{});
 await run('render()');
 assert.match(elements.get('#view').innerHTML,/#manual-dog\/8">Add manual query data/);
});

test('standalone combined preview sends each clipboard field independently',async()=>{
 const requests=[];
 const {run,elements}=fixture(async(url,options)=>{
  requests.push({url,body:JSON.parse(options.body)});
  return response({profiles:[],ancestors:[],children:[],token:'test-token'});
 },'#manual-dog/8');
 const area=value=>({value,handlers:{},addEventListener(event,fn){this.handlers[event]=fn}});
 const pedigree=area('pedigree text'),descendants=area('descendants text');
 const button={disabled:false},form={addEventListener(){},querySelector(){return button},reportValidity(){return true}};
 elements.set('#manual-paste-form',form);
 elements.set('#manual-preview',{innerHTML:''});
 elements.set('#manual-pedigree',pedigree);
 elements.set('#manual-descendants',descendants);
 elements.set('#manual-permission',{checked:true});
 elements.set('#manual-url',area('https://www.centrale-canine.fr/lofselect/chien/test-boxer-8'));
 elements.set('#manual-finish',{checked:false});
 elements.set('#manual-confirm',{});
 run("mountManual({standalone:true,dog:{id:8},task:{source:'centrale-canine'}})");
 const paste=(field,markup)=>field.handlers.paste({clipboardData:{getData:type=>type==='text/html'?markup:field.value},preventDefault(){}});
 paste(pedigree,'<p>Pedigree</p>');
 paste(descendants,'<p>Descendants</p>');
 await form.onsubmit({preventDefault(){}});
 assert.equal(requests[0].url,'/api/dogs/8/manual?source=centrale-canine');
 assert.equal(requests[0].body.mode,'combined');
 assert.equal(requests[0].body.confirm_identity,true);
 assert.deepEqual(requests[0].body.pedigree,{text:'pedigree text',html:'<p>Pedigree</p>'});
 assert.deepEqual(requests[0].body.descendants,{text:'descendants text',html:'<p>Descendants</p>'});
 assert.equal(requests[0].body.finish,false);
});

test('partial manual save retains only the rejected paste and its rich clipboard data',async()=>{
 const requests=[];
 const {run,elements}=fixture(async(url,options)=>{
  const body=JSON.parse(options.body);requests.push(body);
  return response(body.token?{saved:2,review:0,finished:false,skipped_sections:['pedigree']}:{profiles:[],children:[{name:'Puppy'}],warnings:['Pedigree skipped'],skipped_sections:['pedigree'],token:'partial'});
 },'#manual-dog/8');
 const area=value=>({value,handlers:{},addEventListener(event,fn){this.handlers[event]=fn}});
 const pedigree=area('bad pedigree'),descendants=area('valid descendants');
 const button={disabled:false},form={addEventListener(){},querySelector(){return button},reportValidity(){return true}};
 elements.set('#manual-paste-form',form);
 elements.set('#manual-preview',{innerHTML:''});
 elements.set('#manual-pedigree',pedigree);
 elements.set('#manual-descendants',descendants);
 elements.set('#manual-url',area('https://www.centrale-canine.fr/lofselect/chien/test-boxer-8'));
 elements.set('#manual-finish',{checked:true});
 const confirm={};elements.set('#manual-confirm',confirm);
 run("mountManual({standalone:true,dog:{id:8},task:{source:'centrale-canine'}})");
 pedigree.handlers.paste({clipboardData:{getData:type=>type==='text/html'?'<p>Bad</p>':pedigree.value},preventDefault(){}});
 await form.onsubmit({preventDefault(){}});
 assert.match(elements.get('#manual-preview').innerHTML,/Pedigree skipped/);
 await confirm.onclick();
 assert.equal(pedigree.value,'bad pedigree');
 assert.equal(descendants.value,'');
 assert.equal(elements.get('#manual-preview').innerHTML,'');
 await form.onsubmit({preventDefault(){}});
 assert.deepEqual(requests[2].pedigree,{text:'bad pedigree',html:'<p>Bad</p>'});
 assert.equal(requests[2].descendants,undefined);
});

test('data sources explains single JSON objects and automatically generated IDs',async()=>{
 const {run,elements}=fixture(async url=>{
  if(url==='/api/status')return response({conflicts:0,public_registries:[]});
  if(url==='/api/sources')return response([]);
  throw Error('unexpected network request '+url);
 },'#sources');
 await run('render()');
 const html=elements.get('#view').innerHTML;
 assert.match(html,/one JSON dog object, a JSON array, or a CSV file/);
 assert.match(html,/Missing record IDs are generated automatically/);
});

test('manual query shows all grouped indexing directions in one card',()=>{
 const {run}=fixture(async()=>response({}),'#manual');
 const html=run("manualCard({id:1,dog_id:8,name:'Test Boxer',source:'centrale-canine',state:'pending',direction:'down',directions:['down','up-offspring'],task_count:3,reason:'Blocked'})");
 assert.match(html,/Offspring · Offspring ancestors · 3 combined indexing requests/);
 assert.equal((html.match(/Open manual query/g)||[]).length,1);
});

test('manual descendant imports can confirm the selected dog sex when unknown',async()=>{
 const requests=[];
 const {run,elements}=fixture(async(url,options)=>{
  requests.push(JSON.parse(options.body));
  return response({profiles:[],children:[],token:'sex-confirmed'});
 },'#manual-dog/8');
 const html=run("manualDetailPage({standalone:true,task:{source:'centrale-canine',state:'pending',links:[]},dog:{id:8,name:'Test Boxer',sex:'',registrations:[]}})");
 assert.match(html,/id="manual-parent-sex"/);
 assert.match(html,/Female \(dam\)/);
 const known=run("manualDetailPage({standalone:true,task:{source:'centrale-canine',state:'pending',links:[]},dog:{id:8,name:'Test Boxer',sex:'F',registrations:[]}})");
 assert.doesNotMatch(known,/id="manual-parent-sex"/);
 const area=value=>({value,addEventListener(){}});
 const form={addEventListener(){},querySelector(){return {disabled:false}},reportValidity(){return true}};
 elements.set('#manual-paste-form',form);
 elements.set('#manual-preview',{innerHTML:''});
 elements.set('#manual-pedigree',area(''));
 elements.set('#manual-descendants',area('descendants page'));
 elements.set('#manual-url',area('https://www.centrale-canine.fr/lofselect/chien/test-boxer-8'));
 elements.set('#manual-parent-sex',area('F'));
 elements.set('#manual-finish',{checked:false});
 elements.set('#manual-confirm',{});
 run("mountManual({standalone:true,dog:{id:8},task:{source:'centrale-canine'}})");
 await form.onsubmit({preventDefault(){}});
 assert.equal(requests[0].parent_sex,'F');
 assert.equal(requests[0].descendants.text,'descendants page');
});

test('manual query prefills the numeric LOF Select dog URL, but not a search URL',()=>{
 const {run}=fixture(async()=>response({}),'#manual-dog/8');
 const htmlFor=url=>run("manualDetailPage({standalone:true,task:{source:'centrale-canine',state:'pending',links:["+JSON.stringify(url)+"]},dog:{id:8,name:'Test Boxer',sex:'F',registrations:[]}})");
 assert.match(htmlFor('https://www.centrale-canine.fr/lofselect/chien-ws/6243952'),/id="manual-url"[^>]*value="https:\/\/www\.centrale-canine\.fr\/lofselect\/chien-ws\/6243952"/);
 assert.match(htmlFor('https://www.centrale-canine.fr/lofselect/recherche-chien'),/id="manual-url"[^>]*value=""/);
});

test('manual queries default to actionable groups and can reveal covered groups',async()=>{
 const requests=[];
 const {run,elements}=fixture(async url=>{
  requests.push(url);
  if(url==='/api/status')return response({manual_queries:0,conflicts:0});
  if(url.startsWith('/api/manual-queries?'))return response({page:1,page_size:25,total:0,total_pages:1,items:[]});
  throw Error('unexpected network request '+url);
 },'#manual');
 await run('render()');
 assert.match(elements.get('#view').innerHTML,/Show already covered queries/);
 assert.match(elements.get('#view').innerHTML,/No manual queries requiring additional data/);
 assert.equal(requests[1],'/api/manual-queries?page=1&page_size=25');
 await run('manualList.includeCovered=true; render()');
 assert.match(requests[3],/include_covered=true/);
 assert.match(elements.get('#view').innerHTML,/id="manual-include-covered" checked/);
 const covered=run("manualCard({id:1,dog_id:8,name:'Test Boxer',source:'centrale-canine',state:'pending',direction:'up',task_count:1,covered_count:1,coverage:'Both parents are already indexed.',reason:'Blocked'})");
 assert.match(covered,/Already covered:/);
 assert.match(covered,/Both parents are already indexed/);
 const mixed=run("manualCard({id:1,dog_id:8,name:'Test Boxer',source:'centrale-canine',state:'pending',direction:'up',directions:['up','down'],needed_directions:['down'],task_count:2,covered_count:1,reason:'Blocked'})");
 assert.match(mixed,/Still needed: Offspring/);
});

test('conflict review compares raw evidence and renders per-candidate identity actions',()=>{
 const {run}=fixture(async()=>response({}),'#review');
 const html=run("reviewCard({id:9,dog_id:8,dog_name:'Test Boxer',source:'lookup',reason:'ambiguous or insufficient identity evidence',current:'Test Boxer',token:'abc',current_raw:{dog:{name:'<indexed>'}},payload:[{Record:{name:'<reported>'}}],candidates:[{source:'one',source_id:'a',candidate:1,can_merge:true,can_separate:true},{source:'two',source_id:'b',candidate:2,can_separate:true,target_dog_id:5},{source:'three',source_id:'c',candidate:3,decision:'merge',target_dog_id:8}]})");
 assert.match(html,/review-choices review-raw/);
 assert.match(html,/&lt;indexed&gt;/);
 assert.match(html,/&lt;reported&gt;/);
 assert.match(html,/data-choice="merge"[^>]*data-candidate="1"/);
 assert.match(html,/data-choice="separate"[^>]*data-candidate="1"/);
 assert.match(html,/Create separate dog/);
 assert.match(html,/Keep as separate existing dog/);
 assert.match(html,/Merged into indexed dog/);
 assert.doesNotMatch(html,/data-choice="merge"[^>]*data-candidate="[23]"/);
});

test('parent conflict can keep indexed parent and retain disputed source evidence',()=>{
 const {run}=fixture(async()=>response({}),'#review');
 const html=run("reviewCard({id:9,dog_id:8,dog_name:'Test Boxer',source:'registry',reason:'conflicting sire',field:'sire',current:'Indexed Sire',incoming:'Different Sire',token:'abc',can_accept:true,can_keep_source:true})");
 assert.match(html,/data-choice="current_with_source"/);
 assert.match(html,/Keep indexed value \+ add source link/);
 assert.match(html,/data-choice="current"/);
 assert.match(html,/data-choice="incoming"/);
 assert.equal(run("sourceRelationLabel('disputed_sire')"),'Disputed sire report (indexed sire retained)');
 assert.equal(run("sourceRelationLabel('disputed_dam')"),'Disputed dam report (indexed dam retained)');
 const missing=run("reviewCard({id:9,source:'registry',field:'dam',reason:'conflicting dam',current:'Indexed Dam',incoming:'Different Dam',token:'abc'})");
 assert.doesNotMatch(missing,/data-choice="current_with_source"/);
});

test('single conflicting dog identity offers a compatible data merge',()=>{
 const {run}=fixture(async()=>response({}),'#review');
 const html=run("reviewCard({id:9,dog_id:8,dog_name:'Hannibal Optima Grata',source:'boxeren',reason:'conflicting dog identity',current:'Hannibal Optima Grata',incoming:'Hannibal Optima grata · born 2006-06-24',token:'abc',can_merge_dog:true,merge_from:17,merge_warning:'Review differing parents'})");
 assert.match(html,/data-choice="merge_dog"/);
 assert.match(html,/data-merge-from="17"/);
 assert.match(html,/Merge data into indexed dog/);
 assert.match(html,/Dog #17/);
 assert.match(html,/Review differing parents/);
 const blocked=run("reviewCard({id:9,source:'boxeren',reason:'conflicting dog identity',token:'abc',merge_blocked:'Registration differs'})");
 assert.doesNotMatch(blocked,/data-choice="merge_dog"/);
 assert.match(blocked,/Merge unavailable: Registration differs/);
});

test('conflict review offers every reported value, preserves evidence and blocks unsafe choices', () => {
  const {run} = fixture(() => { throw Error('unexpected network request'); });
  const html = run(`reviewCard({id:42,dog_id:1,field:'colour',source:'second',source_id:'2',token:'abc',
    current:'Fawn',incoming:'Brindle',payload:{colour:'Brindle'},value_options:[
      {id:1,value:'Fawn',current:true,evidence:{source:'first'},raw:{colour:'Fawn'}},
      {id:2,value:'Brindle',can_accept:true,evidence:{source:'second'},raw:{colour:'Brindle'}},
      {id:3,value:'White',can_accept:true,evidence:{source:'third',url:'https://example.invalid/3'},raw:{colour:'White'}},
      {id:4,value:'Black',blocked:'Identity not verified',evidence:{source:'fourth'},raw:{colour:'Black'}}
    ]})`);
  assert.match(html,/All available source values/);
  assert.match(html,/data-option="0">Keep indexed value/);
  assert.match(html,/data-option="2">Use this value/);
  assert.match(html,/data-option="3">Use this value/);
  assert.match(html,/https:\/\/example\.invalid\/3/);
  assert.match(html,/Identity not verified/);
  assert.doesNotMatch(html,/data-option="[14]"/);
});

test('review hash restores combined filters and requests the matching page from the server', async () => {
  const requests=[];
  const {run,elements}=fixture(async url=>{
    requests.push(url);
    if(url==='/api/status')return response({conflicts:250});
    return response({...page(2,25,30,[]),types:['conflicting sire','conflicting colour']});
  },'#review?q=Over+The+Moon&type=conflicting+sire&page=2');
  await run('render()');
  const url=new URL(requests.at(-1),'https://example.invalid');
  assert.equal(url.pathname,'/api/conflicts');
  assert.equal(url.searchParams.get('q'),'Over The Moon');
  assert.equal(url.searchParams.get('type'),'conflicting sire');
  assert.equal(url.searchParams.get('page'),'2');
  const html=elements.get('#view').innerHTML;
  assert.match(html,/value="Over The Moon"/);
  assert.match(html,/value="conflicting sire" selected/);
  assert.match(html,/value="conflicting colour"/);
  assert.match(html,/No unresolved conflicts match these filters/);
  assert.match(html,/Review conflicts pagination/);
  assert.match(html,/href="#review">Clear filters/);
  await run("setListPage('review',1,50)");
  assert.equal(run('location.hash'),'#review?q=Over+The+Moon&type=conflicting+sire&page_size=50');
});

test('applying review filters resets the page and retains the chosen type and name', async () => {
  const {run,elements}=fixture(()=>{throw Error('unexpected network request')},'#review?q=Old&page=7&page_size=50');
  elements.set('#review-search',{value:"  D'Artagnan & Co.  "});
  elements.set('#review-type',{value:'conflicting colour'});
  await run('applyReviewFilters()');
  const state=JSON.parse(run('JSON.stringify(reviewFilters(location.hash))'));
  assert.deepEqual(state,{query:"D'Artagnan & Co.",type:'conflicting colour',page:1,size:50});
});

test('dog detail links only unresolved conflicts and safely encodes the dog name', async()=>{
  let pending=3;
  const name="D'Artagnan & Co. / Boxer?";
  const {run,elements}=fixture(async url=>{
    if(url==='/api/status')return response({conflicts:8});
    assert.equal(url,'/api/dogs/8');
    return response({dog:{id:8,name,registrations:[]},parents:{},children:[],observations:[],source_locations:[],pending_conflicts:pending});
  },'#dog/8');
  elements.set('#source-locations',{});
  await run('render()');
  const link=elements.get('#view').innerHTML.match(/href="(#review\?[^"]+)">Conflicts \(3\)/);
  assert.ok(link);
  assert.equal(new URLSearchParams(link[1].split('?')[1]).get('q'),name);
  pending=0;
  await run('render()');
  assert.doesNotMatch(elements.get('#view').innerHTML,/>Conflicts \(/);
});

test('a type that has no outstanding conflicts stays selected until cleared',()=>{
  const {run}=fixture(()=>{throw Error('unexpected network request')});
  const html=run("reviewFilterForm({query:'',type:'conflicting dam'},['conflicting sire'])");
  assert.match(html,/value="conflicting dam" selected/);
  assert.match(html,/value="conflicting sire"/);
});

test('mixed manual groups display only actionable directions and reasons by default',()=>{
 const {run}=fixture(()=>{throw Error('unexpected network request')},'#manual');
 const task={id:2,dog_id:8,name:'Test Boxer',source:'centrale-canine',state:'pending',direction:'down',directions:['up-offspring','down'],needed_directions:['down'],task_count:2,covered_count:1,reason:'Ancestor failure; Offspring failure',needed_reason:'Offspring failure'};
 const normal=run(`manualCard(${JSON.stringify(task)})`);
 assert.match(normal,/Still needed: Offspring/);
 assert.match(normal,/Offspring failure/);
 assert.doesNotMatch(normal,/Offspring ancestors|Ancestor failure|2 combined indexing requests/);
 const including=run(`manualCard(${JSON.stringify(task)},true)`);
 assert.match(including,/Offspring ancestors/);
 assert.match(including,/1 already covered/);
 const detail=run(`manualDetailPage({task:${JSON.stringify(task)},dog:{id:8,name:'Test Boxer',sex:'M',registrations:[]}})`);
 assert.match(detail,/Only the Descendance page is needed/);
 assert.match(detail,/Pedigree page \(optional\)/);
 assert.match(detail,/id="manual-descendants"/);
 assert.doesNotMatch(detail,/Offspring ancestors|Ancestor failure/);
});

test('ambiguous candidates show checked duplicate consolidation and specific blocked reasons',()=>{
 const {run}=fixture(()=>{throw Error('unexpected network request')},'#review');
 const html=run(`reviewCard({id:42,dog_id:8,reason:'ambiguous or insufficient identity evidence',source:'lookup',source_id:'8',token:'abc',payload:[],candidates:[
 {candidate:1,source:'registry-a',source_id:'a',can_merge:true,can_separate:true,target_dog_id:20,merge_from:20,merge_donor:{id:20,name:'Same Boxer',dob:'2020-01-01',sex:'M',registrations:[{registry:'DEMO',registration:'123'}]},merge_warning:'Review differing parent link'},
 {candidate:2,source:'registry-b',source_id:'b',can_separate:true,target_dog_id:21,merge_blocked:'Other dog is an indexing root'},
 {candidate:3,source:'registry-c',source_id:'c',can_separate:true,merge_blocked:'Birth date differs'}
 ]})`);
 assert.match(html,/data-choice="merge"[^>]*data-candidate="1"[^>]*data-merge-from="20">Merge existing dog into indexed dog/);
 assert.match(html,/#dog\/20/);
 assert.match(html,/Same Boxer/);
 assert.match(html,/Review differing parent link/);
 assert.match(html,/Merge unavailable: Other dog is an indexing root/);
 assert.match(html,/Merge unavailable: Birth date differs/);
 assert.match(html,/Keep as separate existing dog/);
 assert.doesNotMatch(html,/data-choice="merge"[^>]*data-candidate="[23]"/);
});

test('manual merge preview requires conflicting choices and shows evidence', () => {
  const {run} = fixture(() => { throw Error('unexpected network request'); });
  const html = run(`mergePreviewPage({survivor:{id:4,name:'First'},donor:{id:8,name:'Second'},children:3,token:'abc',fields:[{key:'name',label:'Name',options:[{value:'First',label:'First',evidence:[{source:'registry',url:'https://example.invalid'}]},{value:'Second',label:'Second',evidence:[]}]},{key:'dob',label:'Date of birth',options:[{value:'2020-01-01',label:'2020-01-01',evidence:[]}]}]})`);
  assert.match(html, /3 distinct indexed offspring/);
  assert.match(html, /select name="name" required/);
  assert.match(html, /Select a value/);
  assert.match(html, /https:\/\/example.invalid/);
  assert.match(html, /Kept automatically/);
  assert.match(html, /data-token="abc"/);
  assert.match(html, /#merge-dog\/8\/4/);
});

test('overview shows only sixteen compact root rows without root actions', () => {
  const {run} = fixture(() => { throw Error('unexpected network request'); });
  const html = run(`rootOverviewTable(Array.from({length:20},(_,i)=>({dog_id:i+1,name:'Root '+(i+1),ancestors:true,ancestor_limit:3,missing_ancestors_only:true,enabled:true})))`);
  assert.equal((html.match(/<tbody>[\s\S]*?<\/tbody>/)[0].match(/<tr>/g)||[]).length,16);
  assert.match(html,/Root 16</);
  assert.doesNotMatch(html,/Root 17</);
  assert.match(html,/3 generations \(missing only\)/);
  assert.doesNotMatch(html,/<button|data-edit|data-refresh|data-remove-root/);
  const management=run("rootCards([{dog_id:1,name:'Root & dog',ancestors:true,ancestor_limit:0,missing_ancestors_only:true,enabled:true}])");
  assert.match(management,/data-remove-root="1"/);
  assert.match(management,/data-root-name="Root &amp; dog"/);
  assert.match(management,/data-edit="1"/);
  assert.match(management,/data-refresh="1"/);
});
