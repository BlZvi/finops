'use strict';
let horizon = '1mo', section = 'overview', fleetRequest, inventory, fleetKube, allResources;
const usd = n => n == null ? '—' : n.toLocaleString('en-US',{style:'currency',currency:'USD'});
const stamp = s => !s || s.startsWith('0001-') ? 'Unknown' :
  new Date(s).toLocaleString('en-GB',{dateStyle:'medium',timeStyle:'short',timeZone:'UTC'})+' UTC';
const fleetFields = ['cloud','account','owner','kind'];
const fleetValue = (r,k) => k==='owner' ? ':'+(r.tags.owner || '') : r[k];
const fleetParams = () => {
  const q=new URLSearchParams({range:horizon});
  for (const k of fleetFields) {
    const value=$('f-'+k).value;
    if (value) q.set(k,k==='owner'?value.slice(1):value);
  }
  return q;
};
function cancelFleet(){fleetRequest?.abort();}
async function fleetAPI(path,body,signal){
  const opts = {signal,cache:'no-store'};
  if(body)Object.assign(opts,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});
  const result=await fetch('/api/v1/'+path,opts);
  const json=await result.json();
  if (!result.ok) throw new Error(json.error || 'Cannot load data.');
  return json;
}
function fleetFilters(){
  let rows=allResources;
  for(const k of fleetFields){
    const id='f-'+k;
    const values=Array.from(new Set(rows.map(r=>fleetValue(r,k)).filter(Boolean))).sort();
    options(id,values,k==='kind'?'All types':'All '+k+'s',v=>k==='cloud'?names[v]:k==='owner'?(v.slice(1)||'Unassigned'):v);
    if($(id).value)rows=rows.filter(r=>fleetValue(r,k)===$(id).value);
  }
}
async function loadFleet(){
  cancelFleet();
  const ctrl=fleetRequest=new AbortController();
  $('refresh').disabled=true;
  $('fleet-body').setAttribute('aria-busy','true');
  message('Reading inventory…');
  try{
    const full=await fleetAPI('resources?range='+horizon,null,ctrl.signal);
    if(ctrl.signal.aborted)return;
    allResources=full.resources;
    fleetFilters();
    const q=fleetParams();
    const [selected,k]=await Promise.all([
      q.size===1 ? full : fleetAPI('resources?'+q,null,ctrl.signal),
      fleetAPI('kubernetes?'+q,null,ctrl.signal)
    ]);
    if(ctrl.signal.aborted)return;
    inventory=selected;
    fleetKube=k;
    const f=inventory.scope;
    $('fleet').hidden=false;
    $('date').textContent=f.source+' · '+stamp(f.asOf);
    $('mode').hidden=false;
    $('mode').textContent=f.demo?'Demo inventory':'Saved inventory';
    const priced=f.count>f.unpriced;
    $('run-cost').textContent=priced?usd(f.runUSD):'—';
    $('priced-total').textContent=(f.count-f.unpriced)+' of '+f.count+' priced';
    $('ttl-cost').textContent=priced?usd(f.plannedUSD):'—';
    $('savings').textContent=priced?usd(f.runUSD-f.plannedUSD)+' below current rates':'No prices available';
    $('waste-cost').textContent=priced?usd(f.reviewUSD):'—';
    $('waste-count').textContent=plural(inventory.resources.filter(r=>r.finding).length,'item')+' flagged';
    const c=f.coverage.owner;
    $('direct-coverage').textContent=c?c.direct+' of '+c.total:'—';
    $('inherited').textContent=c?c.inherited+' inherited · '+c.missing+' missing':'No resources';
    $('inventory-note').textContent='USD estimates from '+stamp(f.asOf)+' to '+stamp(f.end)+
      '. Unpriced items are excluded. Review amounts are already included in the total. Refresh reloads this snapshot. Billing trends use a separate data source.';
    message(f.unpriced?plural(f.unpriced,'resource')+' without a matching rate. Totals are partial.':'',!!f.unpriced);
    renderFleet();
  }catch(e){
    if(ctrl.signal.aborted)return;
    $('fleet').hidden=true;
    message('Inventory unavailable. '+e.message,true);
  }finally{
    if(!ctrl.signal.aborted){$('refresh').disabled=false;$('fleet-body').removeAttribute('aria-busy');}
  }
}
function fleetPanel(title,note){
  const node=el('section',null,'panel fleet-panel');
  node.append(el('h2',title));
  if(note)node.append(el('p',note));
  return node;
}
function fleetTable(head,rows){
  const wrap=el('div',null,'table-scroll fleet-scroll');
  const t=el('table'), headers=t.createTHead().insertRow(), body=t.createTBody();
  for(const label of head)headers.append(el('th',label));
  for(const values of rows){
    const tr=body.insertRow();
    values.forEach((value,i)=>{
      const cell=tr.insertCell();
      if(value instanceof Node)cell.append(value);else cell.textContent=value ?? '—';
      cell.dataset.label=head[i];
    });
  }
  wrap.append(t);
  if(!rows.length)wrap.append(el('p','No matching records.'));
  return wrap;
}
function grouped(rows,fn){
  const m=new Map();
  for(const r of rows){
    const key=fn(r);
    if(!m.has(key))m.set(key,[]);
    m.get(key).push(r);
  }
  return [...m].sort((a,b)=>sum(b[1],'runUSD')-sum(a[1],'runUSD'));
}
function columnButton(label,fn){
  const b=el('button',label,'fleet-link');
  b.onclick=fn;
  return b;
}
function showResource(r){
  modal(r.name,[
    ['Resource ID',r.id],['Cloud account',r.account],['Location',r.location],['Class',r.class],
    ['State',r.state],['Creation date',stamp(r.created)],['Rate source',r.priceSource||'No matching rate'],
    ['Run cost',usd(r.runUSD)],['TTL plan',usd(r.plannedUSD)],['Expiry',r.expires?stamp(r.expires):r.status],
    ...Object.entries(r.tags).map(([k,v])=>[k,v+' ('+r.sources[k]+')'])
  ],...(r.conflicts.length?['Conflicting tags: '+r.conflicts.join(', ')]:[]),
  'Preview only. Nothing is sent or changed.');
  const box=el('div',null,'action-box'), preview=el('p');
  preview.setAttribute('role','status');
  for(const [key,label] of [['notify','Slack draft'],['extend','Extend 24h'],['stop','Stop preview']]){
    const b=el('button',label);
    b.onclick=async()=>{
      try{
        const p=await fleetAPI('actions/preview',{id:r.id,action:key,duration:key==='extend'?'24h':''});
        preview.textContent=p.slackDraft+'\n'+(p.blocked.length?'Blocked. '+p.blocked.join('. ')+'.':'Requires operator approval and a fresh resource check.');
      }catch(e){preview.textContent=e.message;}
    };
    box.append(b);
  }
  $('detail-body').append(box,preview);
}
function showRows(rows,title,life=false){
  const panel=fleetPanel(title,life?'Select a resource for an owner notification, extension or stop preview. No cloud actions run.':'Select a resource to see its source tags, expiry and cost assumptions.');
  const q=el('input');
  q.type='search';q.placeholder='Search resources or tags';q.setAttribute('aria-label',q.placeholder);
  const list=el('div');
  let count=30;
  function update(){
    const search=q.value.trim().toLowerCase();
    const matched=rows.filter(r=>[r.name,r.account,r.kind,r.status,r.class,r.finding,r.id,...Object.values(r.tags)].join(' ').toLowerCase().includes(search));
    list.replaceChildren(fleetTable(['Resource','Type','Owner',life?'Stop policy':'Status',life?'Expires':'TTL','Estimate'],
      matched.slice(0,count).map(r=>[columnButton(r.name,()=>showResource(r)),r.kind,r.tags.owner||'Unassigned',
        life?(r.blocked.length?r.blocked[0]:'Review eligible'):r.finding||r.state,
        life?(r.expires?stamp(r.expires):r.status):(r.tags.ttl||'Missing'),usd(r.runUSD)])));
    if(matched.length>count)list.append(columnButton('Show more ('+(matched.length-count)+' remaining)',()=>{count+=50;update();}));
  }
  q.oninput=()=>{count=30;update();};
  update();panel.append(q,list);
  return panel;
}
function coveragePanel(f){
  const panel=fleetPanel('Tag coverage','Direct tags take priority. Inherited ownership can hide unassigned spend.');
  const keys=['owner','project','ttl','expires_at','environment','team','stack','pipeline','run_id','cost_center','managed_by','schedule','protected','on_expiry'];
  panel.append(fleetTable(['Tag','Direct','Inherited','Missing','Missing spend'],
    keys.filter(key=>f.coverage[key]).map(key=>{
      const c=f.coverage[key];
      return [key,c.direct,c.inherited,c.missing,usd(c.missingUSD)];
    })));
  return panel;
}
// Recursive area split keeps tile area proportional to spend.
function spendMap(rows){
  const panel=fleetPanel('Where the money goes','Area represents cost at current rates. Select a type to filter.');
  const groups=grouped(rows,r=>r.kind).map(([name,list])=>({name,amount:sum(list,'runUSD')})).filter(g=>g.amount>0);
  const root=el('div',null,'spend-map');
  const shades=['#113d47','#00796e','#425fa6','#7166b6','#8f4717','#396a7b'];
  const shown=groups.filter((g,i)=>i<6&&g.amount>=sum(groups,'amount')*.07);
  function layout(items,x,y,w,h){
    if(!items.length)return;
    if(items.length===1){
      const g=items[0];
      const b=el('button');
      b.append(el('span',g.name),el('strong',usd(g.amount)));
      Object.assign(b.style,{left:x+'%',top:y+'%',width:w+'%',height:h+'%',background:shades[groups.indexOf(g)]});
      b.onclick=()=>{$('f-kind').value=g.name;loadFleet();};
      root.append(b);
      return;
    }
    let split=1;
    const total=sum(items,'amount');
    while(split<items.length-1&&sum(items.slice(0,split),'amount')<total*.4)split++;
    const a=items.slice(0,split),b=items.slice(split),ratio=sum(a,'amount')/total;
    if(w*1.8>h){layout(a,x,y,w*ratio,h);layout(b,x+w*ratio,y,w*(1-ratio),h);}
    else{layout(a,x,y,w,h*ratio);layout(b,x,y+h*ratio,w,h*(1-ratio));}
  }
  layout(shown,0,0,100,100);
  if(shown.length)panel.append(root);
  if(shown.length<groups.length)panel.append(el('p','Smaller categories are listed below.'));
  panel.append(fleetTable(['Type','Count','Estimate'],grouped(rows,r=>r.kind).map(([k,list])=>[
    columnButton(k,()=>{$('f-kind').value=k;loadFleet();}),list.length,pricedSum(list)])));
  return panel;
}
function pricedSum(rows){
  return rows.some(r=>r.runUSD!=null)?usd(sum(rows,'runUSD')):'—';
}

function ownership(rows,f){
  const panel=fleetPanel('Ownership by spend','Select an owner to narrow the inventory. Amounts include inherited labels.');
  panel.append(fleetTable(['Owner','Direct','Inherited','Total cost','With TTL'],grouped(rows,r=>r.tags.owner||'').map(([name,list])=>[
    columnButton(name||'Unassigned',()=>{$('f-owner').value=':'+name;loadFleet();}),
    list.filter(r=>r.sources.owner?.startsWith('resource:')).length,
    list.filter(r=>r.sources.owner?.startsWith('inherited:')).length,
    pricedSum(list),list.some(r=>r.plannedUSD!=null)?usd(sum(list,'plannedUSD')):'—'
  ])));
  const teams=fleetPanel('Team and project','Project tags identify workloads within a cloud account.');
  teams.append(fleetTable(['Team','Project','Resources','Estimate'],grouped(rows,r=>JSON.stringify([r.tags.team||'Unassigned',r.tags.project||'No project']))
    .map(([key,list])=>[...JSON.parse(key),list.length,pricedSum(list)])));
  return [panel,teams,coveragePanel(f)];
}
function lifecycle(rows,f){
  const panel=fleetPanel('Expiry timeline','Upcoming expirations use the snapshot time. Selecting a stop preview never stops a VM.');
  const chart=el('div',null,'life-bars');
  const buckets=['Past TTL','Next 24h','1–7 days','Beyond 7 days','No finite TTL'].map(label=>({label,count:0,cost:0}));
  for(const r of rows){
    const left=(Date.parse(r.expires)-Date.parse(f.asOf))/day;
    const bucket=buckets[!r.expires?4:left<=0?0:left<=1?1:left<=7?2:3];
    bucket.count++;bucket.cost+=r.runUSD||0;
  }
  for(const item of buckets){
    const line=el('div');
    const bar=el('progress');bar.max=Math.max(f.runUSD,1);bar.value=item.cost;bar.setAttribute('aria-label',item.label+' share of cost');
    line.append(el('span',item.label+' ('+item.count+')'),bar,el('b',usd(item.cost)));chart.append(line);
  }
  panel.append(chart);
  return [panel,showRows([...rows].sort((a,b)=>(a.expires||'z').localeCompare(b.expires||'z')),'Review lifecycle',true)];
}
function kubePanel(k){
  const panel=fleetPanel('Kubernetes allocation',k.asOf?'Pod snapshot '+stamp(k.asOf)+'. Costs are already included in node VMs.':'No pod inventory for this snapshot.');
  panel.append(el('p',usd(k.nodeUSD)+' node cost · '+usd(k.allocatedUSD)+' assigned · '+usd(k.unallocatedUSD)+' unallocated'));
  if(k.pods.some(p=>p.allocatedUSD==null))panel.append(el('p','Missing node usage or request shares. Pod counts alone cannot establish cost.'));
  const groups=grouped(k.pods,p=>JSON.stringify([p.cluster,p.namespace]));
  panel.append(fleetTable(['Cluster','Namespace','Pods','Running','Allocated'],groups.sort((a,b)=>b[1].length-a[1].length).map(([key,list])=>[
    ...JSON.parse(key),columnButton(String(list.length),()=>{
      modal(JSON.parse(key).join(' / '),list.map(p=>[p.name,p.state+' · '+usd(p.allocatedUSD)]));
    }),list.filter(p=>p.state==='Running').length,list.some(p=>p.allocatedUSD!=null)?usd(sum(list,'allocatedUSD')):'—'
  ])));
  return panel;
}
function estimatePanel(){
  const panel=fleetPanel('Plan a workload','Estimate an environment before it is provisioned. Enter the effective hourly rate per unit in USD.');
  const form=el('div',null,'plan-inputs');
  function input(label,value,type){
    const wrap=el('label',label),i=el('input');i.type=type;i.value=value;
    if(type==='number'){i.min='0';i.step='any';}
    wrap.append(i);form.append(wrap);return i;
  }
  const rate=input('Hourly USD','0.15','number'),qty=input('Units','4','number'),ttl=input('TTL','72h','text'),range=input('Horizon','1mo','text');
  const label=el('label','Schedule'),work=el('select');
  work.add(new Option('Always on',''));work.add(new Option('Weekdays 09–17 UTC','business-hours'));label.append(work);form.append(label);
  const b=el('button','Calculate','calculate'),output=el('p');output.setAttribute('role','status');
  b.onclick=async()=>{
    b.disabled=true;
    try{
      if(!rate.value||!qty.value)throw new Error('Enter an hourly rate and quantity.');
      const result=await fleetAPI('estimate',{hourlyUSD:Number(rate.value),quantity:Number(qty.value),ttl:ttl.value.trim(),range:range.value.trim(),schedule:work.value});
      output.textContent=usd(result.estimate.plannedUSD)+' planned · '+usd(result.estimate.runUSD)+' if left running · '+(result.expires?'Expires '+stamp(result.expires):'No finite expiry');
    }catch(e){output.textContent=e.message;}finally{b.disabled=false;}
  };
  panel.append(form,b,output);
  return panel;
}
function scenarios(f){
  const panel=fleetPanel('Forecast scenarios','The TTL plan applies expiry dates and working hours. Optimized also removes review costs for explicitly unprotected, unmanaged development and test items.');
  const chart=el('div',null,'life-bars');
  for(const [label,value] of [['Current rates',f.runUSD],['TTL plan',f.plannedUSD],['Optimized',f.optimizedUSD]]){
    const line=el('div'),bar=el('progress');bar.value=value;bar.max=Math.max(f.runUSD,1);bar.setAttribute('aria-label',label);
    line.append(el('span',label),bar,el('b',usd(value)));chart.append(line);
  }
  panel.append(chart);
  const budget=el('input'),out=el('p');
  budget.type='number';budget.min='0';budget.step='any';budget.placeholder='Budget remaining in USD';budget.setAttribute('aria-label',budget.placeholder);
  out.setAttribute('role','status');
  budget.oninput=()=>{
    const n=Number(budget.value);
    out.textContent=!n||n<0?'':f.unpriced?'No budget date with incomplete pricing.':n>f.runUSD?'Within budget for this horizon.':
      'Budget reached at current rates on '+stamp(new Date(Date.parse(f.asOf)+n/f.runUSD*(Date.parse(f.end)-Date.parse(f.asOf))).toISOString());
  };
  panel.append(budget,out);
  return panel;
}
function renderFleet(){
  const box=$('fleet-body'),rows=inventory.resources,f=inventory.scope;
  box.replaceChildren();
  for(const button of document.querySelectorAll('[data-section]'))button.setAttribute('aria-pressed',button.dataset.section===section);
  if(section==='overview'){
    const top=el('div',null,'fleet-grid');
    top.append(spendMap(rows),scenarios(f));box.append(top);
    const accounts=fleetPanel('Accounts','Current resource estimates by account. Imported bills remain in Billing trends.');
    accounts.append(fleetTable(['Account','Resources','At current rates','With TTL','For review'],grouped(rows,r=>r.account).map(([name,list])=>[
      columnButton(name,()=>{$('f-account').value=name;loadFleet();}),list.length,pricedSum(list),list.some(r=>r.runUSD!=null)?usd(sum(list,'plannedUSD')):'—',usd(sum(list.filter(r=>r.finding),'runUSD'))
    ])));
    box.append(accounts);
  }else if(section==='items')box.append(showRows(rows,'Resources'));
  else if(section==='owners')box.append(...ownership(rows,f));
  else if(section==='waste')box.append(showRows(rows.filter(r=>r.finding),'Review before cleanup'));
  else if(section==='life')box.append(...lifecycle(rows,f));
  else if(section==='kube')box.append(kubePanel(fleetKube));
  else box.append(estimatePanel());
}
function initFleet(){
  for(const b of document.querySelectorAll('[data-section]'))b.onclick=()=>{section=b.dataset.section;renderFleet();};
  for(const b of document.querySelectorAll('[data-horizon]'))b.onclick=()=>{
    horizon=b.dataset.horizon;
    for(const btn of document.querySelectorAll('[data-horizon]'))btn.setAttribute('aria-pressed',btn===b);
    loadFleet();
  };
  for(const k of fleetFields)$('f-'+k).onchange=loadFleet;
  $('reset-fleet').onclick=()=>{for(const k of fleetFields)$('f-'+k).value='';loadFleet();};
}
