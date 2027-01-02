'use strict';
const $=s=>document.querySelector(s);
const esc=v=>String(v??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const api=async(path,body)=>{const res=await fetch('/api/'+path,body===undefined?{}:{method:'POST',headers:{'Content-Type':'application/json','X-Boxer-Request':'1'},body:JSON.stringify(body)});const data=await res.json();if(!res.ok)throw Error(data.error||'Request failed');return data};
const pill=(v)=>'<span class="pill '+esc(v)+'">'+esc(v)+'</span>';
const dogLink=(id,name)=>'<a class="link" href="#dog/'+Number(id)+'">'+esc(name)+'</a>';
const pageHead=(title,sub,action='')=>'<div class="page-head"><div><h1>'+esc(title)+'</h1><p class="sub">'+esc(sub)+'</p></div>'+action+'</div>';
const empty=message=>'<div class="empty">'+esc(message)+'</div>';
const table=(heads,rows)=>'<div class="tablewrap"><table><thead><tr>'+heads.map(h=>'<th>'+esc(h)+'</th>').join('')+'</tr></thead><tbody>'+rows.map(r=>'<tr>'+r.map(c=>'<td>'+c+'</td>').join('')+'</tr>').join('')+'</tbody></table></div>';
const gen=n=>n===0?'Unlimited':n+' generation'+(n===1?'':'s');
const date=v=>v?new Date(v).toLocaleString():'—';
const defaults={dog_id:0,ancestors:true,ancestor_limit:0,missing_ancestors_only:false,offspring:false,offspring_limit:1,offspring_ancestors:false,enabled:true,refresh_hours:168};
let viewToken=0,searchTimer,noticeTimer,dogRequest=0;
const dogList={page:1,size:50,query:new URLSearchParams(location.search).get('q')||''};
const queueList={page:1,size:50};
const manualList={page:1,size:25,includeCovered:false};
function pageQuery(state,query){
 const params=new URLSearchParams({page:String(state.page),page_size:String(state.size)});
 if(query!==undefined)params.set('q',query);
 return params.toString();
}
function pagination(result,kind){
 const page=Number(result.page),size=Number(result.page_size),total=Number(result.total),pages=Number(result.total_pages);
 const first=total?(page-1)*size+1:0,last=Math.min(page*size,total);
 const button=(label,n,disabled)=>'<button type="button" class="secondary" data-list="'+kind+'" data-page="'+n+'"'+(disabled?' disabled':'')+'>'+label+'</button>';
 return '<div class="pagination" role="navigation" aria-label="'+(kind==='dogs'?'Dog list':kind==='manual'?'Manual queries':kind==='review'?'Review conflicts':'Indexing queue')+' pagination">'+
 '<span class="pagination-count" role="status">'+(total?'Showing '+first.toLocaleString()+'–'+last.toLocaleString()+' of '+total.toLocaleString():'0 results')+'</span>'+
 '<div class="pagination-controls">'+button('First',1,page<=1)+button('Previous',page-1,page<=1)+
 '<label class="page-jump">Page <input type="number" required min="1" max="'+pages+'" value="'+page+'" data-page-jump="'+kind+'" aria-label="Page number"> of '+pages.toLocaleString()+'</label>'+
 button('Next',page+1,page>=pages)+button('Last',pages,page>=pages)+
 '<label class="page-size">Per page <select data-page-size="'+kind+'" aria-label="Results per page">'+[25,50,100,200].map(n=>'<option value="'+n+'"'+(n===size?' selected':'')+'>'+n+'</option>').join('')+'</select></label></div></div>';
}
async function setListPage(kind,page,size){
 if(kind==='review'){
  const state=reviewFilters(location.hash);
  return navigateReview({...state,page,size:size??state.size});
 }
 const state=kind==='dogs'?dogList:kind==='manual'?manualList:queueList;
 state.page=page;
 if(size!==undefined)state.size=size;
 if(kind==='dogs'){clearTimeout(searchTimer);await loadDogs()}
 else await render();
}
function searchDogs(){
 clearTimeout(searchTimer);
 const query=$('#dog-search')?.value||'';
 if(query!==dogList.query){dogList.query=query;dogList.page=1}
 return loadDogs();
}
function notice(message,error=false){const n=$('#notice');n.textContent=message;n.className='notice'+(error?' error':'');n.hidden=false;clearTimeout(noticeTimer);noticeTimer=setTimeout(()=>n.hidden=true,7000)}
function jobActions(j){
 const button=(action,label)=>'<button type="button" class="secondary'+(action==='cancel'?' job-cancel':'')+'" data-job-id="'+Number(j.id)+'" data-job-action="'+action+'" aria-label="'+label+' task for '+esc(j.name)+'">'+label+'</button>';
 if(j.state==='queued')return '<div class="actions job-actions">'+button('pause','Pause')+button('cancel','Cancel')+'</div>';
 if(j.state==='paused')return '<div class="actions job-actions">'+button('resume','Resume')+button('cancel','Cancel')+'</div>';
 return '—';
}
function jobTable(jobs,controls=false){
 if(!jobs.length)return empty('No indexing jobs yet. Add an indexing root to begin.');
 const heads=['Dog',...(controls?['Indexing root']:[]),'Direction','Depth','Status','Attempts','Result',...(controls?['Actions']:[])];
 return table(heads,jobs.map(j=>[dogLink(j.dog_id,j.name),...(controls?[dogLink(j.root_id,j.root_name||('Dog #'+j.root_id))]:[]),esc(({up:'Ancestors',down:'Offspring',self:'Dog only','up-offspring':'Offspring ancestors'})[j.direction]),j.depth,pill(j.state),j.attempts,'<span class="help">'+esc(j.error||'—')+'</span>',...(controls?[jobActions(j)]:[])]));
}
let jobMutationPending=false;
function bulkJobActions(status){
 const button=(action,label,enabled)=>'<button type="button" class="secondary'+(action==='cancel'?' job-cancel':'')+'" data-bulk-job-action="'+action+'"'+(!enabled||jobMutationPending?' disabled':'')+'>'+label+'</button>';
 const queued=Number(status.queued||0),paused=Number(status.paused||0);
 return '<div class="queue-bulk-actions"><div class="actions">'+button('pause','Pause all',queued>0)+button('resume','Resume all',paused>0)+button('cancel','Cancel all',queued+paused>0)+'</div><p class="help">Applies to all queued or paused tasks across every page. Running tasks are unaffected.</p></div>';
}
async function changeJob(b){
 if(jobMutationPending)return;
 const bulk=Boolean(b.dataset.bulkJobAction),action=bulk?b.dataset.bulkJobAction:b.dataset.jobAction;
 if(action==='cancel'&&!window.confirm(bulk?'Cancel all queued and paused tasks in the current indexing runs, across all pages? Already indexed data is kept. Future runs may queue tasks again.':'Cancel this task for the current indexing run? Already indexed data is kept. A future indexing run may queue it again.'))return;
 jobMutationPending=true;
 b.disabled=true;
 document.querySelectorAll('[data-job-action], [data-bulk-job-action]').forEach(button=>button.disabled=true);
 try{
  const result=await api(bulk?'jobs/action':'jobs/'+Number(b.dataset.jobId)+'/action',{action});
  if(bulk){
   const count=Number(result.affected);
   const verb=({pause:'Paused',resume:'Resumed',cancel:'Cancelled'})[action];
   notice(count?verb+' '+count.toLocaleString()+' task'+(count===1?'':'s')+'.':'No eligible tasks to '+action+'.');
  }else notice(({pause:'Task paused.',resume:'Task resumed.',cancel:'Task cancelled.'})[action]);
 }finally{jobMutationPending=false}
 await render();
}
const manualNames={'centrale-canine':'Centrale Canine / LOF Select','afboxer':'AFBoxer','afboxer-exhibitions':'AFBoxer exhibitions','cedia':'CEDIA'};
function manualLink(url){
 try{const u=new URL(url);if(u.protocol!=='https:'||u.username||u.password)return '';return '<a class="link" href="'+esc(u.href)+'" target="_blank" rel="noopener noreferrer">'+esc(u.href)+'</a>'}catch{return ''}
}
const manualDirectionNames={up:'Ancestors',down:'Offspring',self:'Dog only','up-offspring':'Offspring ancestors'};
function manualNeededDirections(t){
 return t.needed_directions?.length?t.needed_directions:t.coverage?[]:t.directions?.length?t.directions:[t.direction];
}
function manualDirections(t,includeCovered=false){
 const directions=includeCovered||t.coverage?(t.directions?.length?t.directions:[t.direction]):manualNeededDirections(t);
 return directions.map(d=>manualDirectionNames[d]||d).filter(Boolean).join(' · ');
}
function manualGroupLabel(t,includeCovered=false){
 const covered=Number(t.covered_count||0),total=Number(t.task_count||1);
 const mixed=covered>0&&!t.coverage;
 const directions=manualDirections(t,includeCovered);
 const count=includeCovered||t.coverage?total:total-covered;
 const needed=manualNeededDirections(t).map(d=>manualDirectionNames[d]||d).filter(Boolean).join(' · ');
 return (!includeCovered&&mixed?'Still needed: ':'')+directions+(count>1?' · '+count+' combined indexing requests':'')+(includeCovered&&mixed?' · '+covered+' already covered · Still needed: '+needed:'');
}
function manualTaskReason(t,includeCovered=false){
 return !includeCovered&&t.covered_count&&!t.coverage?(t.needed_reason||''):t.reason;
}
function manualCard(t,includeCovered=false){
 const reason=manualTaskReason(t,includeCovered);
 return '<article class="conflict"><div class="panel-title"><h3>'+dogLink(t.dog_id,t.name)+'</h3>'+pill(t.state)+'</div><p><strong>'+esc(manualNames[t.source]||t.source)+'</strong> · '+esc(manualGroupLabel(t,includeCovered))+'</p>'+(reason?'<p class="help">'+esc(reason)+'</p>':'')+(t.coverage?'<p class="help"><strong>Already covered:</strong> '+esc(t.coverage)+'</p>':'')+'<div class="actions"><a class="primary" href="#manual/'+Number(t.id)+'">Open manual query</a><button type="button" class="secondary" data-manual-dismiss="'+Number(t.id)+'">Dismiss</button></div></article>';
}
function manualDetailPage(data){
 const t=data.task,d=data.dog,standalone=!!data.standalone;
 const first=(t.links||[])[0]||'';
 const needed=standalone?[]:manualNeededDirections(t);
 const needsDown=needed.includes('down'),needsPedigree=needed.some(d=>['up','up-offspring','self'].includes(d));
 const onlyDown=needsDown&&!needsPedigree,onlyPedigree=needsPedigree&&!needsDown;
 const reason=manualTaskReason(t);
 const scc=t.source==='centrale-canine';
 const direct=first.includes('/chien/')||first.includes('/chien-ws/');
 const linkList=(t.links||[]).map(u=>'<li>'+manualLink(u)+'</li>').join('');
 const reg=(d.registrations||[]).map(r=>r.registry.toUpperCase()+' '+r.registration.toUpperCase()).join(' · ');
 const back=standalone?'<a class="secondary" href="#dog/'+Number(d.id)+'">Back to dog</a>':'<a class="secondary" href="#manual">Back to manual queries</a>';
 const sources=standalone?'<div class="field"><label for="manual-source">Data source</label><select id="manual-source">'+Object.entries(manualNames).map(([id,name])=>'<option value="'+esc(id)+'"'+(id===t.source?' selected':'')+'>'+esc(name)+'</option>').join('')+'</select></div>':'';
 const field=(id,label,required)=>'<div class="field"><label for="'+id+'">'+label+'</label><textarea id="'+id+'" rows="12" maxlength="2097152"'+(required?' required':'')+' placeholder="Paste here using Ctrl+V or Cmd+V"></textarea></div>';
 return pageHead(standalone?'Add manual query data':'Manual query',manualNames[t.source]||t.source,back)+
 '<div class="panel"><div class="panel-title"><h2>'+dogLink(d.id,d.name)+'</h2>'+(standalone?'':pill(t.state))+'</div><p>'+esc([reg,d.dob,d.sex==='M'?'Male':d.sex==='F'?'Female':''].filter(Boolean).join(' · ')||'No registration or birth date known')+'</p>'+
 (standalone?'<p class="help">Import only the pages you provide. This does not start or change automatic indexing.</p>':'<p><strong>'+esc(manualGroupLabel(t))+'</strong></p>'+(reason?'<p class="help">'+esc(reason)+'</p>':'')+(t.coverage?'<p class="help"><strong>Already covered:</strong> '+esc(t.coverage)+'</p>':''))+ 
 '<div class="actions"><button type="button" class="secondary" data-copy-query="'+esc(d.name)+'">Copy name</button>'+((d.registrations||[]).filter(r=>r.registry.toLowerCase()==='lof').map(r=>'<button type="button" class="secondary" data-copy-query="'+esc(r.registration)+'">Copy LOF</button>').join(''))+'</div><ol><li>Open the registry in your own browser and find the selected dog. Only use pages you are authorised to access.</li><li>'+
 (scc?(onlyDown?'Only the Descendance page is needed for this query. Copy the entire page (Ctrl+A, Ctrl+C) into the Descendants field. The Pedigree field is optional. Copy additional descendants pages separately.':onlyPedigree?'Only the Pedigree page is needed for this query. Copy the entire page (Ctrl+A, Ctrl+C) into the Pedigree field. The Descendants field is optional.':'Copy the entire Pedigree page and the Descendance page (Ctrl+A, Ctrl+C). Paste them into their separate fields below. Either field may be left blank. Copy additional descendants pages separately.'):'Copy the relevant listing or exhibition catalogue, including its labels and headings.')+'</li><li>Paste the page URL and preview the extracted records. Do not copy passwords, CAPTCHA answers or private contact information.</li></ol><ul>'+linkList+'</ul></div>'+
 (t.state!=='pending'?empty('This task is no longer pending.'):'<div class="panel"><form id="manual-paste-form" class="form-section">'+sources+
 '<div class="field"><label for="manual-url">Actual page URL</label><input id="manual-url" type="url" required maxlength="1000" value="'+esc(scc&&!direct?'':first)+'" placeholder="https://…"></div>'+
 (scc&&d.sex!=='M'&&d.sex!=='F'?'<div class="field"><label for="manual-parent-sex">Selected dog’s sex</label><select id="manual-parent-sex"><option value="">Automatic (use verified profile)</option><option value="M">Male (sire)</option><option value="F">Female (dam)</option></select><p class="help">If the copied page omits the sex icon, select the verified sex to attach offspring to the correct parent.</p></div>':'')+
 (scc?field('manual-pedigree','Pedigree page'+(onlyDown?' (optional)':''),false)+field('manual-descendants','Descendants page'+(onlyPedigree?' (optional)':''),false):field('manual-content','Copy and paste visible page content',true))+
 '<p class="help">Rich clipboard tables are interpreted when available. The original pasted content is not stored. Only supported pedigree facts are extracted.'+(scc&&!standalone?' One paste serves all matching indexing requests. Follow-up jobs retain their individual generation limits.':'')+'</p>'+
 '<label class="check"><input id="manual-permission" type="checkbox" required> I have permission to use this data and have checked that the page belongs to the correct dog.</label>'+(scc?'<p class="help">For foreign dogs without a published LOF number or matching birth date, this confirmation permits an exact-name profile match. Check the URL and pedigree carefully.</p>':'')+
 '<label class="check"><input id="manual-finish" type="checkbox" '+(standalone||!scc&&!needsDown?'checked':'')+'> '+(standalone?'Return to the dog after saving (leave unchecked to paste another page)':'Complete the supplied sections after saving (leave unchecked to paste another page)')+'</label>'+
 '<div class="actions"><button class="primary" type="submit">Preview extracted records</button>'+(standalone?'':'<button type="button" class="secondary" data-manual-dismiss="'+Number(t.id)+'">Dismiss task</button>')+'</div><div id="manual-preview"></div></form></div>');
}
function manualPreviewHTML(preview){
 const ref=r=>r?esc([r.name,r.registry&&r.registration?r.registry+' '+r.registration:'',r.dob].filter(Boolean).join(' · ')):'—';
 const row=(r,kind)=>[esc(kind),ref(r),ref(r.sire),ref(r.dam),esc(r.sex||'—'),esc(r.colour||'—')];
 const ancestors=new Map((preview.ancestors||[]).map(a=>[a.position,a.dog]));
 const rows=[...(preview.profiles||[]).map(r=>row(r,'Selected dog')),...(preview.ancestors||[]).map(a=>row({...a.dog,sire:ancestors.get(a.position*2),dam:ancestors.get(a.position*2+1)},'Ancestor · generation '+Math.floor(Math.log2(a.position)))),...(preview.children||[]).map(r=>row(r,'Offspring candidate'))];
 return '<h3>Review extracted records</h3>'+((preview.warnings||[]).map(w=>'<p class="help"><strong>Warning:</strong> '+esc(w)+'</p>').join(''))+'<p class="help">Check the names and parent relationships before saving. Conflicting identities or unverified links go to conflict review; unrelated dogs are not imported.</p>'+table(['Evidence','Dog','Sire','Dam','Sex','Colour'],rows)+'<button type="button" class="primary" id="manual-confirm">Confirm and save</button>';
}
function mountManual(data){
 const form=$('#manual-paste-form');if(!form)return;
 const preview=$('#manual-preview'),standalone=!!data.standalone,scc=data.task.source==='centrale-canine';
 const endpoint=standalone?'dogs/'+Number(data.dog.id)+'/manual?source='+encodeURIComponent(data.task.source):'manual-queries/'+Number(data.task.id)+'/paste';
 const fields=scc?['manual-pedigree','manual-descendants']:['manual-content'];
 const rich=new Map();
 let payload=null,token=null,revision=0;
 const reset=()=>{revision++;payload=null;token=null;preview.innerHTML=''};
 for(const id of fields){
  const area=$('#'+id);
  area.addEventListener('paste',ev=>{
   const markup=ev.clipboardData?.getData('text/html')||'';
   reset();rich.set(id,markup);
   // Only capture rich markup from the clipboard; never render it.
   if(markup){const plain=ev.clipboardData.getData('text/plain');if(plain){ev.preventDefault();area.value=plain}}
  });
  area.addEventListener('input',()=>{rich.delete(id);reset()});
 }
 const source=$('#manual-source');
 if(source)source.addEventListener('change',()=>{location.hash='#manual-dog/'+Number(data.dog.id)+'/'+encodeURIComponent(source.value)});
 form.addEventListener('change',reset);$('#manual-url').addEventListener('input',reset);
 const readField=id=>{
  const value={text:$('#'+id).value,html:rich.get(id)||''};
  if(value.text.length+value.html.length>2097152)throw Error('Paste a smaller section of the page (maximum 2 MB per field).');
  return value;
 };
 form.onsubmit=async ev=>{
  ev.preventDefault();reset();const current=revision,button=form.querySelector('button[type="submit"]');button.disabled=true;
  try{
   const input={url:$('#manual-url').value.trim(),mode:scc?'combined':'listing',finish:$('#manual-finish').checked};
   if(scc){
    const sex=$('#manual-parent-sex')?.value;if(sex)input.parent_sex=sex;
    if($('#manual-permission')?.checked)input.confirm_identity=true;
    const pedigree=readField('manual-pedigree'),descendants=readField('manual-descendants');
    if(pedigree.text.trim()||pedigree.html.trim())input.pedigree=pedigree;
    if(descendants.text.trim()||descendants.html.trim())input.descendants=descendants;
    if(!input.pedigree&&!input.descendants)throw Error('Paste a pedigree page, a descendants page, or both.');
   }else Object.assign(input,readField('manual-content'));
   const result=await api(endpoint,input);
   if(current!==revision)return;
   payload=input;token=result.token;preview.innerHTML=manualPreviewHTML(result);
   $('#manual-confirm').onclick=async()=>{
    if(!payload||!token||!form.reportValidity())return;
    const save=$('#manual-confirm');save.disabled=true;
    try{const result=await api(endpoint,{...payload,token});const skipped=result.skipped_sections||[];notice(result.saved+' records saved; '+result.review+' sent to conflict review.'+(skipped.length?' Skipped fields were retained; correct them and preview again.':''));if(skipped.length){for(const id of fields){if(!skipped.includes(id.replace('manual-',''))){$('#'+id).value='';rich.delete(id)}}reset();return}if(result.finished||!standalone&&!manualList.includeCovered&&result.actionable_finished)location.hash=standalone?'#dog/'+Number(data.dog.id):'#manual';else{for(const id of fields)$('#'+id).value='';rich.clear();reset();await render()}}catch(e){notice(e.message,true);save.disabled=false}
   };
  }catch(e){if(current===revision)notice(e.message,true)}finally{button.disabled=false}
 };
}
function rootAncestorLabel(r){
 return r.ancestors?gen(r.ancestor_limit)+(r.missing_ancestors_only?' (missing only)':''):'Off';
}
function rootOverviewTable(roots){
 if(!roots.length)return empty('No indexing roots yet. Add a Boxer to start building your pedigree database.');
 return table(['Dog','Ancestors','Offspring','Status','Next refresh'],roots.slice(0,16).map(r=>[dogLink(r.dog_id,r.name),esc(rootAncestorLabel(r)),esc(r.offspring?gen(r.offspring_limit):'Off'),pill(r.enabled?'enabled':'paused'),esc(r.enabled?date(r.next_run):'—')]));
}
function rootCards(roots){return roots.length?'<div class="root-list">'+roots.map(r=>'<article class="root-card"><div class="root-top"><div><h2>'+dogLink(r.dog_id,r.name)+'</h2><p class="help">Next refresh: '+esc(r.enabled?date(r.next_run):'Paused')+'</p></div><div class="actions">'+pill(r.enabled?'enabled':'paused')+'<button class="secondary" data-edit="'+r.dog_id+'">Configure</button><button class="secondary" data-refresh="'+r.dog_id+'" '+(r.enabled?'':'disabled')+'>↻ Index now</button><button type="button" class="secondary job-cancel" data-remove-root="'+Number(r.dog_id)+'" data-root-name="'+esc(r.name)+'">Remove root</button></div></div><div class="root-specs"><div><small>Ancestors</small><strong>'+esc(rootAncestorLabel(r))+'</strong></div><div><small>Offspring</small><strong>'+esc(r.offspring?gen(r.offspring_limit):'Off')+'</strong></div><div><small>Refresh interval</small><strong>'+r.refresh_hours+' hours</strong></div></div></article>').join('')+'</div>':empty('No indexing roots yet. Add a Boxer to start building your pedigree database.')}
function sourceRelationLabel(relation){
 return ({record:'Direct record',sire:'Referenced as sire',dam:'Referenced as dam',disputed_sire:'Disputed sire report (indexed sire retained)',disputed_dam:'Disputed dam report (indexed dam retained)'})[relation]||'Source evidence';
}
function renderSourceLocations(container,locations){
 if(!locations.length){container.textContent='No source links or filenames recorded yet. Older file imports can be reimported to capture their filenames.';container.className='empty';return}
 const wrap=document.createElement('div');wrap.className='tablewrap';
 const tableEl=document.createElement('table'),head=tableEl.createTHead().insertRow();
 for(const label of ['Source','Evidence','Location']){const th=document.createElement('th');th.textContent=label;head.append(th)}
 const body=tableEl.createTBody();
 for(const item of locations){
  const row=body.insertRow(),source=row.insertCell(),evidence=row.insertCell(),location=row.insertCell();
  source.textContent=item.source+' / '+item.source_id;
  const relation=sourceRelationLabel(item.relation);
  evidence.textContent=relation+(item.kind==='lookup'?' · API lookup':item.kind==='file'?' · File':' · Online record');
  location.className='source-location';
  if(item.kind==='file'){location.textContent=item.location;continue}
  // Recheck supplied URLs in the browser. Never interpret filenames or source data as HTML.
  try{
   const url=new URL(item.location);
   if(!['http:','https:'].includes(url.protocol)||url.username||url.password)throw Error('Invalid link');
   const link=document.createElement('a');link.className='link';link.href=url.href;link.target='_blank';link.rel='noopener noreferrer';link.textContent=item.location;location.append(link);
  }catch{location.textContent='Unavailable link'}
 }
 wrap.append(tableEl);container.append(wrap);
}
function reviewEvidence(e){
 const links=[];
 if(e.url){try{const u=new URL(e.url);if(['http:','https:'].includes(u.protocol)&&!u.username&&!u.password)links.push('<a class="link" href="'+esc(u.href)+'" target="_blank" rel="noopener noreferrer">Open source ↗</a>')}catch{}}
 for(const f of e.files||[])links.push('<span class="source-tag">'+esc(f)+'</span>');
 return '<div class="review-evidence"><strong>'+esc(e.source)+'</strong>'+(e.source_id?' / '+esc(e.source_id):'')+(e.value?'<div>'+esc(e.value)+'</div>':'')+(links.length?'<div class="actions">'+links.join('')+'</div>':'')+'</div>';
}
function reviewCandidate(c,e){
 const base=reviewEvidence(e);
 const button=(choice,label)=>'<button type="button" class="'+(choice==='merge'?'primary':'secondary')+'" data-review="'+Number(c.id)+'" data-choice="'+choice+'" data-token="'+esc(c.token)+'" data-candidate="'+Number(e.candidate)+'" data-merge-from="'+Number(e.merge_from||0)+'">'+label+'</button>';
 if(e.decision)return '<div class="review-candidate">'+base+'<p class="help"><strong>'+esc(e.decision==='merge'?'Merged into indexed dog':'Kept separate')+'</strong> · '+dogLink(e.target_dog_id,'Dog #'+e.target_dog_id)+'</p></div>';
 const donor=e.merge_donor;
 const match=e.target_dog_id?'<p class="help">Existing match: '+dogLink(e.target_dog_id,donor?donor.name+' (Dog #'+e.target_dog_id+')':'Dog #'+e.target_dog_id)+(donor?esc(' · '+[donor.dob,donor.sex,...(donor.registrations||[]).map(r=>r.registry+' '+r.registration)].filter(Boolean).join(' · ')):'')+'</p>':'';
 const mergeBlockReason=e.merge_blocked||e.blocked||'This candidate cannot be safely merged with the indexed identity.';
 const blocked=!e.can_merge?'<p class="help">Merge unavailable: '+esc(mergeBlockReason)+'</p>':'';
 return '<div class="review-candidate">'+base+match+'<div class="actions">'+(e.can_merge?button('merge',e.merge_from?'Merge existing dog into indexed dog':'Merge data into indexed dog'):'')+(e.can_separate?button('separate',e.target_dog_id?'Keep as separate existing dog':'Create separate dog'):'')+'</div>'+(e.can_merge&&e.merge_from?'<p class="help">Consolidate existing '+dogLink(e.merge_from,'Dog #'+e.merge_from)+' into the selected dog. The selected dog ID is retained.</p>':'')+(e.merge_warning?'<p class="help">'+esc(e.merge_warning)+'</p>':'')+blocked+(e.blocked&&e.blocked!==mergeBlockReason?'<p class="help">'+esc(e.blocked)+'</p>':'')+'</div>';
}
// Store the filters in the hash so dog links, reloads and Back/Forward
// all restore the same review. Only send actual filter values to the API.
function reviewFilters(hash){
 const params=new URLSearchParams(hash.split('?')[1]||'');
 const page=Number(params.get('page')||1),size=Number(params.get('page_size')||25);
 return {query:params.get('q')||'',type:params.get('type')||'',page:Number.isSafeInteger(page)&&page>0?page:1,size:[25,50,100,200].includes(size)?size:25};
}
function reviewQuery(state){
 const params=new URLSearchParams(pageQuery(state,state.query));
 if(state.type)params.set('type',state.type);
 return params.toString();
}
function reviewHash(state){
 const params=new URLSearchParams();
 if(state.query)params.set('q',state.query);
 if(state.type)params.set('type',state.type);
 if(state.page>1)params.set('page',String(state.page));
 if(state.size!==25)params.set('page_size',String(state.size));
 return '#review'+(params.toString()?'?'+params.toString():'');
}
function navigateReview(state){
 const hash=reviewHash(state);
 if(location.hash===hash)return render();
 location.hash=hash;
}
function applyReviewFilters(){
 const state=reviewFilters(location.hash);
 return navigateReview({...state,query:$('#review-search').value.trim(),type:$('#review-type').value,page:1});
}
function dogConflictsLink(d,count){
 return Number(count)>0?'<a class="secondary" href="'+esc(reviewHash({query:d.name,type:'',page:1,size:25}))+'">Conflicts ('+Number(count)+')</a>':'';
}
function reviewFilterForm(state,types){
 // A selected type may have disappeared after resolving its last conflict.
 // Retain it until the user explicitly changes or clears the filter.
 const available=[...new Set([...(types||[]),...(state.type?[state.type]:[])])].sort();
 return '<form id="review-filter-form" class="review-filters"><div class="field"><label for="review-search">Dog name</label><input id="review-search" type="search" value="'+esc(state.query)+'" placeholder="Search dog name"></div><div class="field"><label for="review-type">Conflict type</label><select id="review-type"><option value="">All conflict types</option>'+available.map(type=>'<option value="'+esc(type)+'"'+(type===state.type?' selected':'')+'>'+esc(type.charAt(0).toUpperCase()+type.slice(1))+'</option>').join('')+'</select></div><div class="actions"><button class="secondary" type="submit">Search</button><a class="quiet" href="#review">Clear filters</a></div></form>';
}
function reviewPage(state,result){
 const filtered=state.query||state.type;
 return pageHead('Review conflicts','Compare the indexed value with every available source report and choose which value to keep. Unverified identities and invalid pedigree links cannot be accepted automatically.')+'<div class="panel">'+reviewFilterForm(state,result.types)+(result.items.length?result.items.map(reviewCard).join(''):empty(filtered?'No unresolved conflicts match these filters.':'No unresolved conflicts.'))+pagination(result,'review')+'</div>';
}
function reviewCard(c){
 const sources=items=>(items||[]).map(reviewEvidence).join('');
 const field=({name:'Registered name',dob:'Date of birth',sex:'Sex',colour:'Coat colour',registration:'Registration number',sire:'Sire (father)',dam:'Dam (mother)'})[c.field];
 const label=v=>c.field==='sex'?({M:'Male',F:'Female'})[v]||v:v;
 const compare=c.current||c.incoming?'<div class="review-choices"><div class="review-choice"><h4>Currently indexed</h4><strong class="review-value">'+esc(label(c.current)||'Not recorded')+'</strong>'+sources(c.current_sources)+'</div><div class="review-choice"><h4>Reported by source</h4><strong class="review-value">'+esc(label(c.incoming)||'See candidates below')+'</strong>'+sources(c.incoming_sources)+'</div></div>':'';
 const options=c.value_options||[];
 const valueButton=(o,label)=>'<button type="button" class="'+(o?'primary':'secondary')+'" data-review="'+Number(c.id)+'" data-choice="value_choice" data-token="'+esc(c.token)+'" data-option="'+Number(o)+'">'+label+'</button>';
 const allValues=options.length?'<h4>All available source values</h4><div class="review-choices">'+options.map(o=>'<div class="review-choice"><strong class="review-value">'+esc(label(o.value))+'</strong>'+reviewEvidence(o.evidence)+(o.blocked?'<p class="help">'+esc(o.blocked)+'</p>':'')+(o.can_accept?'<div class="actions">'+valueButton(o.id,'Use this value')+'</div>':o.current&&!o.blocked?'<p class="help">Matches indexed value</p>':'')+'<details><summary>Raw report</summary><pre>'+esc(JSON.stringify(o.raw,null,2))+'</pre></details></div>').join('')+'</div>':'';
 const candidates=(c.candidates||[]).length?'<h4>Search candidates</h4>'+c.candidates.map(e=>reviewCandidate(c,e)).join(''):'';
 const mergeDog=c.reason==='conflicting dog identity'&&c.token?(c.can_merge_dog?'<div class="actions review-actions"><button type="button" class="primary" data-review="'+Number(c.id)+'" data-choice="merge_dog" data-token="'+esc(c.token)+'" data-merge-from="'+Number(c.merge_from||0)+'">Merge data into indexed dog</button>'+(c.merge_from?'<span class="help">Consolidate existing '+dogLink(c.merge_from,'Dog #'+c.merge_from)+' into this dog.</span>':'')+'</div>'+(c.merge_warning?'<p class="help">'+esc(c.merge_warning)+'</p>':''):(c.merge_blocked?'<p class="help">Merge unavailable: '+esc(c.merge_blocked)+'</p>':'')):'';
 const choice=c.field&&c.token?'<div class="actions review-actions">'+(options.length&&c.current?valueButton(0,'Keep indexed value'):'<button class="secondary" data-review="'+c.id+'" data-choice="current" data-token="'+esc(c.token)+'">Keep indexed value</button>')+(c.can_keep_source?'<button class="secondary" data-review="'+c.id+'" data-choice="current_with_source" data-token="'+esc(c.token)+'">Keep indexed value + add source link</button>':'')+(options.length?'':c.can_accept?'<button class="primary" data-review="'+c.id+'" data-choice="incoming" data-token="'+esc(c.token)+'">Use '+esc(c.source)+' value</button>':'<span class="help">Changing to this value is not safe without additional identity evidence.</span>')+'</div>':'<div class="actions"><button class="secondary" data-ack="'+c.id+'">Dismiss without changing data</button></div>';
 return '<article class="conflict"><h3>'+esc(field||c.reason)+'</h3><div class="actions">'+pill('review')+(field&&c.reason==='conflicting dog identity'?'<span class="source-tag">'+esc(c.reason)+'</span>':'')+(c.dog_id?dogLink(c.dog_id,c.dog_name||'Dog #'+c.dog_id):'')+'<span class="source-tag">'+esc(c.source)+' / '+esc(c.source_id)+'</span></div><p>'+esc(c.explanation)+'</p>'+compare+allValues+candidates+mergeDog+choice+'<details><summary>Raw source evidence</summary><div class="review-choices review-raw"><div class="review-choice"><h4>Currently indexed</h4><p class="help">Canonical dog and stored observations</p><pre>'+esc(c.current_raw?JSON.stringify(c.current_raw,null,2):'No indexed evidence recorded.')+'</pre></div><div class="review-choice"><h4>Reported by source</h4><p class="help">Original conflict payload</p><pre>'+esc(JSON.stringify(c.payload,null,2))+'</pre></div></div></details></article>';
}
// Manual consolidation is intentionally separate from automatic identity review.
function mergeSearchHash(id,q,page=1){
 return '#merge-dog/'+Number(id)+'?'+new URLSearchParams({q,page:String(page)});
}
function mergeDogSummary(d,title){
 const regs=(d.registrations||[]).map(r=>r.registry.toUpperCase()+' '+r.registration.toUpperCase()).join(' · ');
 return '<div class="review-choice"><h3>'+esc(title)+'</h3><p>'+dogLink(d.id,d.name)+' · #'+Number(d.id)+'</p><p>'+esc([d.dob,d.sex,d.colour,regs].filter(Boolean).join(' · ')||'No further details')+'</p></div>';
}
function mergeSearchPage(d,q,result){
 const rows=result.items.filter(x=>x.id!==d.id);
 const nav=(label,page,disabled)=>disabled?'':'<a class="secondary" href="'+esc(mergeSearchHash(d.id,q,page))+'">'+label+'</a>';
 return pageHead('Merge dogs','Find the other indexed record representing the same dog.','<a class="secondary" href="#dog/'+Number(d.id)+'">Cancel</a>')+
 '<div class="panel">'+mergeDogSummary(d,'Dog to keep')+'<form id="merge-search-form" data-dog="'+Number(d.id)+'" class="toolbar"><input name="q" aria-label="Search dogs" type="search" placeholder="Search name or registration number" value="'+esc(q)+'"><button class="secondary" type="submit">Search</button></form>'+
 (rows.length?table(['Name','Birth date','Sex','Colour',''],rows.map(x=>[dogLink(x.id,x.name)+' · #'+Number(x.id),esc(x.dob||'—'),esc(x.sex||'—'),esc(x.colour||'—'),'<a class="secondary" href="#merge-dog/'+Number(d.id)+'/'+Number(x.id)+'">Compare & merge</a>'])):empty('No other dogs on this page.'))+
 '<div class="pagination"><span>Page '+Number(result.page)+' of '+Number(result.total_pages)+'</span><div class="actions">'+nav('Previous',result.page-1,result.page<=1)+nav('Next',result.page+1,result.page>=result.total_pages)+'</div></div></div>';
}
function mergePreviewPage(p){
 const a=p.survivor,b=p.donor;
 const source=e=>'<li>'+esc(e.source)+(e.source_id?' / '+esc(e.source_id):'')+(e.value?' · '+esc(e.value):'')+(e.url? ' <a href="'+esc(e.url)+'" target="_blank" rel="noopener noreferrer">Open source ↗</a>':'')+(e.files?.length?' · '+esc(e.files.join(', ')):'')+'</li>';
 const fields=p.fields.map(f=>{
  const options=f.options||[],conflict=options.length>1;
  return '<div class="review-choice"><h3>'+esc(f.label)+'</h3>'+
   (!options.length?'<p class="help">Unknown in both records</p>':conflict?'<label class="field"><span>Choose value to keep</span><select name="'+esc(f.key)+'" required><option value="">Select a value…</option>'+options.map(o=>'<option value="'+esc(o.value)+'">'+esc(o.label)+'</option>').join('')+'</select></label>':'<p><strong>'+esc(options[0].label)+'</strong> <span class="help">Kept automatically</span></p>')+
   options.map(o=>'<details><summary>'+esc(o.label)+' — source evidence</summary><ul>'+o.evidence.map(source).join('')+'</ul></details>').join('')+'</div>';
 }).join('');
 const controls='<div class="actions"><a class="secondary" href="#merge-dog/'+Number(b.id)+'/'+Number(a.id)+'">Swap dog to keep</a><a class="secondary" href="#merge-dog/'+Number(a.id)+'">Choose another dog</a><a class="secondary" href="#dog/'+Number(a.id)+'">Cancel</a></div>';
 return pageHead('Review manual merge','Confirm both records represent the same dog.',controls)+
 '<div class="panel"><div class="review-choices">'+mergeDogSummary(a,'Keep this dog ID')+mergeDogSummary(b,'Absorb this dog')+'</div><p><strong>'+Number(p.children)+' distinct indexed offspring</strong> will be linked to the merged dog. Source links, observations and related indexing records are retained.</p>'+
 (p.blocked?'<p class="help"><strong>Merge unavailable:</strong> '+esc(p.blocked)+'</p>':'')+
 '<form id="merge-confirm-form" data-dog="'+Number(a.id)+'" data-other="'+Number(b.id)+'" data-token="'+esc(p.token)+'"><div class="review-choices">'+fields+'</div><details><summary>Raw source evidence for both dogs</summary><div class="review-choices review-raw"><div class="review-choice"><h3>'+esc(a.name)+'</h3><pre>'+esc(JSON.stringify(p.survivor_raw,null,2))+'</pre></div><div class="review-choice"><h3>'+esc(b.name)+'</h3><pre>'+esc(JSON.stringify(p.donor_raw,null,2))+'</pre></div></div></details><div class="field"><label class="check"><input type="checkbox" required> I confirm these records are the same dog. The absorbed dog ID will be removed; there is no automatic unmerge.</label></div><p class="help">Conflicting registration numbers not selected will cease to be canonical registrations but remain in the merge audit and original source evidence. Compatible LOF aliases are kept together.</p><button class="primary" type="submit"'+(p.blocked?' disabled':'')+'>Merge dogs</button><p role="alert" id="merge-error"></p></form></div>';
}
async function render(){
 const token=++viewToken,hash=location.hash.slice(1)||'overview',page=hash.split(/[/?]/)[0],target=$('#view');
 if(typeof pedigree!=='undefined')pedigree.dispose(hash);
 const section=page==='dog'||page==='manual-dog'||page==='merge-dog'?'dogs':page;
 const titles={overview:'Overview',dogs:'Dogs',roots:'Indexing roots',pedigree:'Pedigree',sources:'Data sources',jobs:'Indexing queue',manual:'Manual queries',review:'Review conflicts'};
 document.querySelectorAll('nav a').forEach(el=>el.classList.toggle('active',el.dataset.nav===section));
 $('#breadcrumb').textContent='Workspace / '+(titles[section]||'Overview');
 try{
  const status=await api('status');if(token!==viewToken)return;$('#review-count').textContent=status.conflicts||'';if($('#manual-count'))$('#manual-count').textContent=status.manual_queries||'';
  let html='',sourceLocations=null,manualData=null;
  if(page==='overview'){
   const [roots,jobs]=await Promise.all([api('roots'),api('jobs?page=1&page_size=8')]);if(token!==viewToken)return;
   html=pageHead('Pedigree overview','Build a connected pedigree database around the Boxers you choose.','<button class="primary" data-add>＋ Index a dog</button>')+
   '<div class="stat-grid">'+[['Indexed dogs',status.dogs,'Unique canonical records'],['Indexing roots',status.roots,'Active selections'],['Pending jobs',status.queued+status.running,status.running+' running · '+(status.paused??0)+' paused'],['Review needed',status.conflicts,status.failed+' failed jobs']].map(([l,n,s])=>'<div class="stat"><small>'+esc(l)+'</small><strong>'+n+'</strong><span>'+esc(s)+'</span></div>').join('')+'</div>'+
   (status.catalogue===0&&!status.api_enabled&&!(status.public_registries||[]).some(s=>s.enabled)?'<div class="intro"><div><h2>Connect your first data source</h2><p>Import an authorised pedigree file, then choose the dogs whose family trees you want to index.</p></div><a class="primary" href="#sources">Import data</a></div>':'')+
   '<div class="panel"><div class="panel-title"><h2>Indexing roots</h2><a class="link" href="#roots">Manage roots →</a></div>'+rootOverviewTable(roots)+'</div><div class="panel"><div class="panel-title"><h2>Recent indexing work</h2><a class="link" href="#jobs">View queue →</a></div>'+jobTable(jobs.items)+'</div>';
  }else if(page==='dogs'){
   const q=dogList.query;
   html=pageHead('Dogs','Search the canonical database and explore pedigrees.','<button class="primary" data-add>＋ Index a dog</button>')+'<div class="panel"><div class="toolbar"><input id="dog-search" type="search" placeholder="Search name or registration number" value="'+esc(q)+'"><button class="secondary" id="search-button">Search</button></div><div id="dog-results"></div></div>';
  }else if(page==='dog'){
   const id=Number(hash.split('/')[1]);const data=await api('dogs/'+id);if(token!==viewToken)return;const d=data.dog;sourceLocations=data.source_locations||[];
   const node=(p,role)=>p?'<a class="tree-node" href="#dog/'+p.id+'"><small>'+role+'</small><strong>'+esc(p.name)+'</strong><small>'+esc(p.dob||'Unknown birth date')+'</small></a>':'<div class="tree-node"><small>'+role+'</small><strong>Unknown</strong></div>';
   html=pageHead(d.name,'Dog #'+d.id+' · '+(d.sex==='M'?'Male':d.sex==='F'?'Female':'Unknown sex'),'<div class="actions"><a class="secondary" href="#pedigree/'+d.id+'">Visualize pedigree</a><a class="secondary" href="#manual-dog/'+Number(d.id)+'">Add manual query data</a><a class="secondary" href="#merge-dog/'+Number(d.id)+'">Merge with another dog</a>'+dogConflictsLink(d,data.pending_conflicts)+'<button class="primary" data-edit="'+d.id+'">'+(data.root?'Configure indexing':'Index this dog')+'</button></div>')+
   '<div class="grid2"><div class="panel"><h2>Dog details</h2><div class="detail-grid"><div><small>Date of birth</small>'+esc(d.dob||'Unknown')+'</div><div><small>Colour</small>'+esc(d.colour||'Unknown')+'</div></div><h2>Registrations</h2>'+ (d.registrations.length?table(['Registry','Number'],d.registrations.map(r=>[esc(r.registry.toUpperCase()),esc(r.registration.toUpperCase())])):empty('No verified registration'))+'</div>'+
   '<div class="panel"><h2>Parentage</h2><p class="sub">Select a parent to continue through the pedigree.</p><div class="parent-tree"><div class="tree-node current"><small>Selected dog</small><strong>'+esc(d.name)+'</strong></div><div class="connector"></div><div class="tree-parents">'+node(data.parents.sire,'Sire')+node(data.parents.dam,'Dam')+'</div></div></div></div>'+
   '<div class="panel"><h2>Indexed offspring ('+data.children.length+')</h2>'+(data.children.length?table(['Name','Birth date','Sex'],data.children.map(x=>[dogLink(x.id,x.name),esc(x.dob||'—'),esc(x.sex||'—')])):empty('No indexed offspring. Enable offspring indexing to look for descendants.'))+'</div>'+
   '<div class="panel"><h2>Source links and files ('+sourceLocations.length+')</h2><div id="source-locations"></div></div>'+
   '<div class="panel"><h2>Source evidence ('+data.observations.length+')</h2>'+ (data.observations.length?data.observations.map(o=>'<div class="conflict"><details><summary><strong>'+esc(o.source)+'</strong> · '+esc(o.source_id)+' <span class="source-tag">'+esc(date(o.observed_at))+'</span></summary><pre>'+esc(JSON.stringify(o.payload,null,2))+'</pre></details></div>').join(''):empty('No verified source observations yet.'))+'</div>';
  }else if(page==='merge-dog'){
   const [route,query='']=hash.split('?'),[,dogID,otherID]=route.split('/'),id=Number(dogID);
   if(!Number.isSafeInteger(id)||id<1)throw Error('Invalid dog ID.');
   if(otherID!==undefined){
    const other=Number(otherID);if(!Number.isSafeInteger(other)||other<1||other===id)throw Error('Choose a different indexed dog.');
    const preview=await api('dogs/'+id+'/merge/'+other);if(token!==viewToken)return;html=mergePreviewPage(preview);
   }else{
    const data=await api('dogs/'+id);if(token!==viewToken)return;
    const params=new URLSearchParams(query),q=params.get('q')??data.dog.name,page=Math.max(1,Number(params.get('page'))||1);
    const result=await api('dogs?'+pageQuery({page,size:25},q));if(token!==viewToken)return;html=mergeSearchPage(data.dog,q,result);
   }
  }else if(page==='pedigree'){
   html=pedigree.page(hash);
  }else if(page==='roots'){
   const roots=await api('roots');if(token!==viewToken)return;html=pageHead('Indexing roots','Choose exactly which dogs and family branches to follow.','<button class="primary" data-add>＋ Index a dog</button>')+rootCards(roots);
  }else if(page==='sources'){
   const sources=await api('sources');if(token!==viewToken)return;
   html=pageHead('Data sources','Add authorised data to the source catalogue. Only selected family branches are indexed.')+
   '<div class="grid2"><div class="panel"><h2>Import records</h2><p class="sub">Upload one JSON dog object, a JSON array, or a CSV file. Missing record IDs are generated automatically.</p><form id="import-form" class="form-section"><div class="field"><label for="source-name">Source name</label><input id="source-name" list="registry-source-names" required maxlength="80" placeholder="e.g. My pedigree files"><datalist id="registry-source-names">'+(status.public_registries||[]).map(s=>'<option value="'+esc(s.id)+'">'+esc(s.name)+'</option>').join('')+'</datalist></div><div class="field"><label for="source-file">Data file</label><input id="source-file" type="file" accept=".json,.csv" required><p class="help">Up to 20 MB request size and 50,000 records. Reusing the same source name and IDs updates existing catalogue records.</p></div><div class="field"><label class="check"><input type="checkbox" required> I have permission to use these records in my private database.</label></div><button class="primary" type="submit">Import to catalogue</button></form></div>'+
   '<div class="panel"><h2>Connected sources</h2><p class="sub">Catalogue records are not counted as indexed dogs.</p><div class="form-section">'+(sources.length?table(['Source','Records'],sources.map(s=>[esc(s.source),s.count])):empty('No source files imported.'))+'<div class="conflict"><h3>Authorised API connector</h3>'+pill(status.api_enabled?'enabled':'disabled')+'<p class="help">Configured using the SOURCE_API_URL environment variable.</p></div></div></div></div><div class="panel"><h2>Public registries</h2><p class="sub">Enable supported sources with PUBLIC_REGISTRIES only after confirming permission.</p>'+table(['Source','Status','Capabilities'],(status.public_registries||[]).map(s=>['<a href="'+esc(s.url)+'" target="_blank" rel="noopener noreferrer">'+esc(s.name)+'</a>',pill(s.enabled?'enabled':'disabled'),esc(s.capability)+(s.terms_url?' · <a href="'+esc(s.terms_url)+'" target="_blank" rel="noopener noreferrer">Terms of use</a>':'')]))+'</div>';
  }else if(page==='jobs'){
   const jobs=await api('jobs?'+pageQuery(queueList));if(token!==viewToken)return;queueList.page=jobs.page;html=pageHead('Indexing queue','Pause or cancel queued tasks, or resume paused tasks. Running tasks finish normally. Changes apply to the current indexing run.','<div class="actions"><a class="secondary" href="#manual">Manual queries ('+Number(status.manual_queries||0)+')</a><button class="secondary" id="queue-refresh">↻ Refresh queue</button></div>')+'<div class="stat-grid queue-stats">'+[['Queued',status.queued],['Running',status.running],['Paused',status.paused??0],['Cancelled',status.cancelled??0],['Failed',status.failed],['Review items',status.conflicts]].map(([l,n])=>'<div class="stat"><small>'+l+'</small><strong>'+n+'</strong></div>').join('')+'</div><div class="panel">'+bulkJobActions(status)+jobTable(jobs.items,true)+pagination(jobs,'jobs')+'</div>';
  }else if(page==='manual-dog'){
   const id=Number(hash.split('/')[1]),source=hash.split('/')[2]||'centrale-canine';
   if(!Number.isSafeInteger(id)||id<1||!Object.hasOwn(manualNames,source))throw Error('Invalid dog or source.');
   manualData=await api('dogs/'+id+'/manual?source='+encodeURIComponent(source));if(token!==viewToken)return;html=manualDetailPage(manualData);
  }else if(page==='manual'){
   const id=Number(hash.split('/')[1]);
   if(id){manualData=await api('manual-queries/'+id);if(token!==viewToken)return;html=manualDetailPage(manualData)}
   else{const tasks=await api('manual-queries?'+pageQuery(manualList)+(manualList.includeCovered?'&include_covered=true':''));if(token!==viewToken)return;manualList.page=tasks.page;html=pageHead('Manual queries','Complete failed lookups where additional pedigree or offspring evidence may be needed. Requests for the same dog and registry are combined.','<button type="button" class="secondary" id="manual-refresh">↻ Refresh</button>')+'<div class="panel"><div class="field"><label class="check"><input type="checkbox" id="manual-include-covered" '+(manualList.includeCovered?'checked':'')+'> Show already covered queries</label><p class="help">Ancestor requests with both parents already indexed are hidden by default, even when the dog has conflicts. Review those disagreements on Review conflicts. Profile-only requests at a generation limit may remain visible if identity evidence is incomplete or conflicting. Offspring searches remain visible when more children could exist.</p></div>'+(tasks.items.length?tasks.items.map(t=>manualCard(t,manualList.includeCovered)).join(''):empty(manualList.includeCovered?'No pending manual queries.':'No manual queries requiring additional data.'))+pagination(tasks,'manual')+'</div>'}
  }else if(page==='review'){
   const state=reviewFilters(location.hash);
   const result=await api('conflicts?'+reviewQuery(state));if(token!==viewToken)return;
   html=reviewPage(state,result);
  }else{html=pageHead('Page not found','Choose a page from the navigation.')}
  if(token!==viewToken)return;target.innerHTML=html;if(sourceLocations!==null)renderSourceLocations($('#source-locations'),sourceLocations);
  if(page==='pedigree'){await pedigree.mount(hash,token)}
  if(manualData)mountManual(manualData);
  if(page==='dogs'){
   $('#dog-search')?.addEventListener('input',()=>{
    clearTimeout(searchTimer);
    dogList.query=$('#dog-search').value;dogList.page=1;
    // Invalidate in-flight searches immediately, not only after debounce.
    dogRequest++;
    $('#dog-results').innerHTML=empty('Searching…');
    searchTimer=setTimeout(()=>{if(token===viewToken)loadDogs()},250);
   });
   await loadDogs();
  }
 }catch(e){if(token===viewToken)target.innerHTML=empty(e.message)}
}
async function loadDogs(){
 const token=viewToken,request=++dogRequest;
 try{
  const result=await api('dogs?'+pageQuery(dogList,dogList.query));
  if(token!==viewToken||request!==dogRequest||!$('#dog-results'))return;
  dogList.page=result.page;
  const rows=result.items;
  $('#dog-results').innerHTML=(rows.length?table(['Name','Date of birth','Sex','Colour','Indexing'],rows.map(d=>[dogLink(d.id,d.name),esc(d.dob||'—'),esc(d.sex||'—'),esc(d.colour||'—'),'<div class="actions"><a class="secondary" href="#pedigree/'+d.id+'">Pedigree</a><button class="secondary" data-edit="'+d.id+'">Configure</button></div>'])):empty('No dogs match this search.'))+pagination(result,'dogs');
 }catch(e){if(token===viewToken&&request===dogRequest){notice(e.message,true);if($('#dog-results'))$('#dog-results').innerHTML=empty(e.message)}}
}
function rootDialog(r=defaults,d=null,dutchURL="",cdfURL="",sccURL="",wdURL="",baURL=""){
 const form=$('#dialog-form');$('#dialog-title').textContent=d?'Configure '+d.name:'Index a Boxer';$('#dialog-error').textContent='';
 $('#dialog-body').innerHTML=(d?'':'<div class="field"><label for="seed-name">Registered name</label><input id="seed-name" required maxlength="300" placeholder="Enter registered dog name"></div>')+
 '<div class="fields"><div class="field"><label for="registry">Registry</label><input id="registry" placeholder="NHSB" value="'+esc(d?.registrations?.[0]?.registry||'')+'"></div><div class="field"><label for="registration">Registration number</label><input id="registration" placeholder="Registration number" value="'+esc(d?.registrations?.[0]?.registration||'')+'"></div></div><div class="fields"><div class="field"><label for="dob">Birth date</label><input id="dob" type="date" value="'+esc(d?.dob||'')+'"></div><div class="field"><label for="sex">Sex</label><select id="sex"><option value="">Unknown</option><option value="M">Male</option><option value="F">Female</option></select></div></div><div class="field"><label for="dutch-url">Dutch Dog Data profile URL (optional)</label><input id="dutch-url" type="url" placeholder="https://www.dutchdogdata.nl/Home/Details/…" value="'+esc(dutchURL)+'"><p class="help">Search is automatic; provide a profile URL only if needed to resolve an ambiguous match.</p></div><div class="field"><label for="cdf-url">Chiens de France profile URL (optional)</label><input id="cdf-url" type="url" placeholder="https://www.chiens-de-france.com/chien/…" value="'+esc(cdfURL)+'"><p class="help">A profile URL bypasses the experimental name search. Boxer breeder-site profile URLs are also accepted.</p></div><div class="field"><label for="scc-url">Centrale Canine profile URL (optional)</label><input id="scc-url" type="url" placeholder="https://www.centrale-canine.fr/lofselect/chien/…" value="'+esc(sccURL)+'"><p class="help">LOF Select searches automatically; provide a URL only if needed.</p></div><div class="field"><label for="wd-url">Working-Dog profile URL (optional)</label><input id="wd-url" type="url" placeholder="https://en.working-dog.com/dogs-details/…" value="'+esc(wdURL)+'"><p class="help">Provide a profile URL only if needed to identify an ambiguous dog.</p></div><div class="field"><label for="ba-url">Breed Archive profile URL (optional)</label><input id="ba-url" type="url" placeholder="https://boxer.breedarchive.com/animal/view/…" value="'+esc(baURL)+'"><p class="help">Use an identified Boxer profile only with the archive’s written automated access permission.</p></div><div class="form-section"><div class="setting"><label class="check"><input type="checkbox" id="enabled" '+(r.enabled?'checked':'')+'> Enable indexing</label></div><div class="setting"><label class="check"><input type="checkbox" id="ancestors" '+(r.ancestors?'checked':'')+'> Index ancestors</label><input aria-label="Ancestor generations, zero means unlimited" id="ancestor-limit" type="number" min="0" max="100" required value="'+r.ancestor_limit+'"></div><div class="field"><label class="check"><input type="checkbox" id="missing-ancestors-only" '+(r.missing_ancestors_only?'checked':'')+'> Only index missing ancestors</label><p class="help">Skip source lookups when both parents are already linked, and continue through their saved parent links to the generation limit. Also applies to ancestors of offspring.</p></div><div class="setting"><label class="check"><input type="checkbox" id="offspring" '+(r.offspring?'checked':'')+'> Index offspring</label><input aria-label="Offspring generations, zero means unlimited" id="offspring-limit" type="number" min="0" max="100" required value="'+r.offspring_limit+'"></div><p class="help">A generation limit of 0 means unlimited.</p><div class="field"><label class="check"><input id="offspring-ancestors" type="checkbox" '+(r.offspring_ancestors?'checked':'')+'> Also index ancestors of discovered offspring</label></div><div class="setting"><label for="refresh-hours">Refresh interval (hours)</label><input type="number" id="refresh-hours" min="1" max="8760" required value="'+r.refresh_hours+'"></div><p class="help">In normal mode, recently indexed ancestor branches are reused for this interval and the selected root is refreshed. Missing-only mode searches incomplete pedigrees regardless of when they were last checked.</p></div>';
 $('#sex').value=d?.sex||'';$('#dialog').showModal();
 form.onsubmit=async ev=>{ev.preventDefault();const btn=$('#dialog-submit');btn.disabled=true;try{
  const root={dog_id:d?.id||0,ancestors:$('#ancestors').checked,ancestor_limit:Number($('#ancestor-limit').value),missing_ancestors_only:$('#missing-ancestors-only').checked,offspring:$('#offspring').checked,offspring_limit:Number($('#offspring-limit').value),offspring_ancestors:$('#offspring-ancestors').checked,enabled:$('#enabled').checked,refresh_hours:Number($('#refresh-hours').value)};
  const dog={name:d?.name||$('#seed-name').value.trim(),registry:$('#registry').value.trim(),registration:$('#registration').value.trim(),dob:$('#dob').value,sex:$('#sex').value};
  await api('roots',{root,dog,dutch_dog_data_url:$('#dutch-url').value.trim(),chiens_de_france_url:$('#cdf-url').value.trim(),centrale_canine_url:$('#scc-url').value.trim(),working_dog_url:$('#wd-url').value.trim(),breed_archive_url:$('#ba-url').value.trim()});$('#dialog').close();notice('Indexing configuration saved.');await render();
 }catch(e){$('#dialog-error').textContent=e.message}finally{btn.disabled=false}}
}
document.addEventListener('click',async ev=>{
 const b=ev.target.closest('button');if(!b)return;
 try{
  if(b.hasAttribute('data-add'))rootDialog();
  else if(b.dataset.edit){const d=await api('dogs/'+b.dataset.edit);rootDialog(d.root||defaults,d.dog,d.dutch_dog_data_url||"",d.chiens_de_france_url||"",d.centrale_canine_url||"",d.working_dog_url||"",d.breed_archive_url||"")}
  else if(b.dataset.refresh){b.disabled=true;await api('roots/'+b.dataset.refresh+'/refresh',{});notice('Indexing run queued.');await render()}
  else if(b.dataset.removeRoot){
   if(!window.confirm('Remove indexing root '+b.dataset.rootName+'? Its scheduled jobs and manual queries will be removed. All dog data, pedigrees and source evidence will be retained.'))return;
   b.disabled=true;await api('roots/'+Number(b.dataset.removeRoot)+'/remove',{});notice('Indexing root removed. All indexed dog data retained.');await render()
  }
  else if(b.dataset.jobAction||b.dataset.bulkJobAction){await changeJob(b)}
  else if(b.dataset.copyQuery){await navigator.clipboard.writeText(b.dataset.copyQuery);notice('Copied to clipboard.')}
  else if(b.dataset.manualDismiss){if(!window.confirm('Dismiss all pending requests for this dog and registry without saving? A later scheduled run may discover them again.'))return;b.disabled=true;await api('manual-queries/'+Number(b.dataset.manualDismiss)+'/dismiss',{});notice('Manual query dismissed.');if(location.hash.includes('/'))location.hash='#manual';else await render()}
  else if(b.dataset.review){
   const choice=b.dataset.choice,body={choice,token:b.dataset.token};
   if(choice==='value_choice')body.option=Number(b.dataset.option);
   if(choice==='merge_dog'&&!window.confirm(Number(b.dataset.mergeFrom)?'Confirm these two indexed records represent the same dog? The duplicate will be consolidated into the selected dog, retaining existing values and source evidence.':'Confirm that the reported profile represents the same dog? Missing compatible values and source evidence will be added.'))return;
   if(choice==='merge'||choice==='separate'){
    if(!window.confirm(choice==='merge'?(Number(b.dataset.mergeFrom)?'Confirm these two indexed records represent the same dog? The duplicate will be consolidated into the selected dog, retaining existing values and source evidence. There is no automatic unmerge.':'Confirm this source candidate is the same dog and import its data? Existing conflicting values will remain subject to review.'):'Confirm this candidate is a different dog? Its data will be stored separately, using an existing match if one exists.'))return;
    body.candidate=Number(b.dataset.candidate);
   }
   b.disabled=true;const result=await api('conflicts/'+b.dataset.review+'/resolve',body);
   notice(choice==='merge_dog'?'Dog data merged into indexed dog.':choice==='merge'?'Candidate data merged into indexed dog.':choice==='separate'?'Candidate kept as separate dog #'+result.dog_id+'.':(choice==='incoming'||choice==='value_choice'&&body.option!==0)?'Source value saved.':choice==='current_with_source'?'Indexed parent retained; disputed source link saved.':'Indexed value retained.');await render()
  }
  else if(b.dataset.ack){await api('conflicts/'+b.dataset.ack+'/ack',{});notice('Conflict acknowledged; no records were merged.');await render()}
  else if(b.dataset.list&&b.dataset.page){await setListPage(b.dataset.list,Number(b.dataset.page))}
  else if(b.id==='search-button')await searchDogs();
  else if(b.id==='refresh-page'||b.id==='queue-refresh'||b.id==='manual-refresh')await render();
  else if(b.id==='close-dialog'||b.id==='cancel-dialog')$('#dialog').close();
 }catch(e){b.disabled=false;notice(e.message,true);if(b.dataset.jobAction||b.dataset.bulkJobAction)await render()}
});
document.addEventListener('change',async ev=>{
 const el=ev.target;
 if(el.id==='review-type'){await applyReviewFilters()}
 else if(el.id==='manual-include-covered'){manualList.includeCovered=el.checked;manualList.page=1;await render()}
 else if(el.dataset.pageSize){await setListPage(el.dataset.pageSize,1,Number(el.value))}
 else if(el.dataset.pageJump){
  const page=Number(el.value);
  if(!Number.isSafeInteger(page)||page<1||page>Number(el.max)){
   el.reportValidity();
   return;
  }
  await setListPage(el.dataset.pageJump,page);
 }
});
document.addEventListener('keydown',ev=>{
 if(ev.key==='Enter'&&ev.target.id==='dog-search'){ev.preventDefault();searchDogs()}
 if(ev.key==='Enter'&&ev.target.dataset.pageJump){ev.preventDefault();ev.target.blur()}
});
document.addEventListener('submit',async ev=>{
 if(ev.target.id==='review-filter-form'){ev.preventDefault();await applyReviewFilters();return}
 if(ev.target.id==='merge-search-form'){
  ev.preventDefault();location.hash=mergeSearchHash(ev.target.dataset.dog,ev.target.elements.q.value);return;
 }
 if(ev.target.id==='merge-confirm-form'){
  ev.preventDefault();const form=ev.target,b=form.querySelector('button[type="submit"]');
  if(b.disabled)return;
  const choices={};for(const select of form.querySelectorAll('select[name]'))choices[select.name]=select.value;
  b.disabled=true;const error=form.querySelector('#merge-error');error.textContent='';
  try{
   const result=await api('dogs/'+Number(form.dataset.dog)+'/merge/'+Number(form.dataset.other),{token:form.dataset.token,choices});
   notice('Dogs merged. '+result.offspring+' indexed offspring retained.');location.hash='#dog/'+Number(result.dog_id);
  }catch(e){error.textContent=e.message;b.disabled=false}
  return;
 }
 if(ev.target.id!=='import-form')return;ev.preventDefault();const b=ev.target.querySelector('button');b.disabled=true;
 try{const file=$('#source-file').files[0];if(!file)throw Error('Choose a file');if(file.size>15*1024*1024)throw Error('File too large; split it into smaller batches');const format=file.name.toLowerCase().endsWith('.csv')?'csv':'json';const result=await api('import',{source:$('#source-name').value.trim(),format,filename:file.name,data:await file.text()});notice(result.count+' source records imported.'+(result.generated_ids?' Generated local IDs for '+result.generated_ids+' records.':'')+' Refresh an indexing root to index matching records.');await render()}catch(e){notice(e.message,true)}finally{b.disabled=false}
});
window.addEventListener('hashchange',render);
window.setInterval(()=>{if(!jobMutationPending&&!$('#dialog').open&&!document.activeElement?.closest('.pagination-controls')&&['overview','jobs'].includes(location.hash.slice(1)||'overview'))render()},10000);
render();
