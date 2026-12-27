'use strict';
let insightPage='changes', insightRequest, analysisData;
const insightQuery=new URLSearchParams({window:'7d',range:'1mo',usageDays:'14'});
const inUSD=n=>n==null?'—':(n>=.005?'+':'')+usd(n);
const pct=n=>n==null?'—':n.toFixed(1)+'%';
const localCost=(n,c)=>n==null?'—':n.toLocaleString('en-US',{minimumFractionDigits:2,maximumFractionDigits:2})+' '+c;
function cancelInsights(){insightRequest?.abort();}
function initInsights(){
  $('in-account').onchange=()=>{
    insightQuery.set('account',$('in-account').value);
    loadInsights();
  };
  for(const b of document.querySelectorAll('[data-insight]'))b.onclick=()=>{
    insightPage=b.dataset.insight;
    if(analysisData)renderInsights();
  };
}
async function loadInsights(){
  cancelInsights();
  const req=insightRequest=new AbortController();
  $('in-body').setAttribute('aria-busy','true');
  $('refresh').disabled=true;
  message('Comparing observations…');
  try {
    const d=await fleetAPI('insights?'+insightQuery,null,AbortSignal.any([req.signal,AbortSignal.timeout(25000)]));
    if(req.signal.aborted)return;
    analysisData=d;
    options('in-account',d.accounts,'All accounts');
    if(insightQuery.get('account')&&!d.accounts.includes(insightQuery.get('account'))){
      insightQuery.delete('account');return loadInsights();
    }
    $('date').textContent=[d.personalOwner?'Owner '+d.personalOwner:'',d.forecast?'Snapshot '+stamp(d.forecast.asOf):'', d.billingError?'':d.drivers.length?'Billing window ends '+date(d.through,true):'No bills in selected period'].filter(Boolean).join(' · ');
    $('mode').hidden=false;
    $('mode').textContent=d.billingDemo?(d.forecast?.demo?'Demo data':'Demo bills'):d.forecast?.demo?'Demo inventory':d.personalOwner?'My costs':'Cost analysis';
    message(d.billingError?'Billing history unavailable. Inventory can still be reviewed.':'',d.billingError);
    renderInsights();
  }catch(e){
    if(req.signal.aborted)return;
    analysisData=null;
    $('in-body').replaceChildren();
    message('Analysis unavailable. '+e.message+' Use Refresh to retry.',true);
  }finally{
    if(!req.signal.aborted){$('refresh').disabled=false;$('in-body').removeAttribute('aria-busy');}
  }
}
function insightSelect(parent,label,key,choices,selected=insightQuery.get(key)){
  const wrap=el('label',label,'in-select'),select=el('select');
  select.id='in-'+key;
  for(const [v,name] of choices)select.add(new Option(name,v));
  select.value=String(selected);
  select.onchange=()=>{insightQuery.set(key,select.value);loadInsights();};
  wrap.append(select);parent.append(wrap);
}
function inPanel(title,copy){
  const p=fleetPanel(title,copy);
  $('in-body').append(p);
  return p;
}
function inMetrics(panel,items){
  const dl=el('dl',null,'in-kpis');
  for(const [title,value,detail] of items){
    const group=el('div');
    group.append(el('dt',title),el('dd',value),el('dd',detail));
    dl.append(group);
  }
  panel.append(dl);
}
function inTable(panel,head,rows,empty='No matching records.'){
  if(!rows.length){panel.append(el('p',empty,'in-empty'));return;}
  const stage=el('div'),more=el('button','Show more','fleet-link');
  let n=30;
  const render=()=>{
    stage.replaceChildren(fleetTable(head,rows.slice(0,n)));
    more.hidden=n>=rows.length;
    more.textContent='Show '+Math.min(30,rows.length-n)+' more of '+rows.length;
  };
  more.onclick=()=>{n+=30;render()};
  render();panel.append(stage,more);
}
function inChart(panel,obs){
  const compact=obs.length<=5;
  const area=el('div',null,compact?'in-trace in-compact':'in-trace');
  const max=Math.max(.000001,...obs.map(o=>o.dailyUSD));
  for(const [i,o] of obs.entries()){
    const bar=el('button');
    const name=stamp(o.at)+' · '+(o.count===o.unpriced?'No priced resources':usd(o.dailyUSD)+'/day')+' · '+o.count+' resources';
    bar.setAttribute('aria-label',name);bar.title=name;
    const height=el('span');
    height.style[compact?'width':'height']=(o.dailyUSD/max*100)+'%';
    if(compact)bar.append(el('strong',stamp(o.at)));
    bar.append(height);
    if(compact)bar.append(el('strong',o.count===o.unpriced?'—':usd(o.dailyUSD)));
    bar.className=i===obs.length-1?'latest':i===analysisData.compare?'baseline':'';
    bar.onclick=()=>modal('Inventory observation',[['Collected',stamp(o.at)],['Items',o.count],['Priced cost per day',o.count===o.unpriced?'—':usd(o.dailyUSD)],['Unpriced',o.unpriced]]);
    area.append(bar);
  }
  panel.append(area);
  if(compact)return;
  const labels=el('div',null,'in-dates');
  labels.append(el('span',stamp(obs[0].at)),el('span',stamp(obs.at(-1).at)));
  panel.append(labels);
}
function changesView(d,link){
  const obs=d.observations;
  if(obs.length<2){
    inPanel('Inventory history','Collect two snapshots of the same targets with inventory --history-dir and point this dashboard at that directory.');
    return;
  }
  const a=obs[d.compare],b=obs.at(-1),changes=d.changes;
  const top=inPanel('Daily cost at each collection','Select a bar to see the resource count and pricing gaps. Estimates use rates recorded at collection time.');
  insightSelect(top,'Compare with','compare',obs.slice(0,-1).map((o,i)=>[i,stamp(o.at)]),d.compare);
  inMetrics(top,[
    ['Latest daily rate',b.count===b.unpriced?'—':usd(b.dailyUSD),b.count+' resources'],
    ['Baseline',a.count===a.unpriced?'—':usd(a.dailyUSD),a.count+' resources'],
    ['Change per day',a.count===a.unpriced||b.count===b.unpriced?'—':inUSD(b.dailyUSD-a.dailyUSD),a.unpriced+b.unpriced?'Partial pricing':a.count&&b.count?'All resources priced':'Incomplete history'],
    ['Changes',changes.length,'Including tag edits']
  ]);
  if(obs.some(o=>o.count>o.unpriced))inChart(top,obs);
  else top.append(el('p','No priced resources in this scope.','in-empty'));
  const list=inPanel('What changed?','A missing resource may have left the collection scope. Confirm removal in its provider.');
  inTable(list,['Resource','Owner','Change','Created','Before / day','Now / day','Difference'],changes.map(c=>[
    link(c.id,c.name),[c.previousOwner,c.owner].filter(Boolean).join(' → ')||'Unassigned',c.why.join(', '),stamp(c.created),usd(c.beforeUSD),usd(c.afterUSD),inUSD(c.differenceUSD)
  ]),'No resource changes since the selected collection.');
}
function billView(d){
  const panel=inPanel('What changed on the bill?',d.billingDemo?'Demo charges. Inventory comparisons require matching sample accounts.':'Group changes by service, project and owner. Missing records can reflect billing delays or a new workload.');
  insightSelect(panel,'Compare periods','window',[['7d','7 days'],['30d','30 days'],['90d','90 days']]);
  const through=el('input');through.type='date';through.value=d.through;
  through.max=new Date(Date.now()-day).toISOString().slice(0,10);
  through.setAttribute('aria-label','Billing through');
  through.onchange=()=>{if(through.reportValidity()){insightQuery.set('through',through.value);loadInsights();}};
  panel.append(through);
  if(!d.drivers.length){panel.append(el('p','No bills for these dates. Load a billing export or sync an allocation reader.','in-empty'));return;}
  panel.append(el('p','From '+date(d.from,true)+' through '+date(d.through,true)+', compared with the period starting '+date(d.previous,true)+'.'));
  for(const currency of new Set(d.drivers.map(x=>x.currency))){
    const rows=d.drivers.filter(x=>x.currency===currency);
    const table=inPanel(currency+' · Recorded charges','A dash indicates no record. The difference compares recorded amounts. Check the number of days with charges before inferring savings.');
    const fmt=n=>localCost(n,currency);
    const delta=sum(rows,'change'),top=rows.find(x=>x.change*delta>0);
    inMetrics(table,[['Previous period',fmt(sum(rows,'before')),'Recorded net costs'],['Current period',fmt(sum(rows,'now')),rows.length+' groups'],['Net change',fmt(delta),delta>0?'Increase':delta<0?'Decrease':'Unchanged']]);
    if(top)table.append(el('p','Largest '+(delta>0?'increase':'decrease')+' came from '+(top.service||'all services')+' in '+top.account+' ('+(top.owner||'Unassigned')+'), '+fmt(top.change)+'.','in-explain'));
    inTable(table,['Cloud / account','Service','Project','Owner','Days before / now','Before','Now','Change'],rows.map(x=>[
      names[x.cloud]+' / '+x.account,x.service||'All services',x.project||'—',x.owner||'Unassigned',x.beforeDays+' / '+x.days,x.beforeDays?fmt(x.before):'—',x.days?fmt(x.now):'—',fmt(x.change)
    ]));
  }
  const recon=inPanel('Inventory vs. bill','Compare matching UTC days in USD. The gap may include untracked services, credits, discounts and differences between observations.');
  inTable(recon,['Account','Matched days','Inventory estimate','Recorded bill','Bill minus estimate'],d.reconciliation.map(x=>[x.account,x.days,usd(x.estimatedUSD),usd(x.billedUSD),inUSD(x.differenceUSD)]),'No complete days with matching inventory and USD charges. Real and demo data stay separate.');
}
function groupView(d,byID){
  const p=inPanel('Environments','Grouped by cloud account, project, environment and stack. The first expiry may affect only part of a workload. Costs exclude unpriced members.');
  insightSelect(p,'Forecast','range',[['1h','Hour'],['1d','Day'],['1w','Week'],['1mo','Month'],['1y','Year']]);
  const members=g=>columnButton(g.ids.length+' items',()=>modal(g.stack||g.project||g.account,g.ids.map(id=>{const r=byID.get(id);return [r.name,r.kind+' · '+usd(r.runUSD)+' · '+(r.tags.owner||'Unassigned')]})));
  inTable(p,['Account','Project','Environment / stack','Owner','Resources','First expiry','No expiry','Unpriced','At current rates','With TTL'],d.governance.environments.map(g=>[
    g.account,g.project||'—',[g.environment,g.stack].filter(Boolean).join(' / ')||'—',g.owners.join(', ')||'Unassigned',members(g),stamp(g.firstExpiry),g.noExpiry,g.unpriced,
    g.unpriced===g.ids.length?'—':usd(g.runUSD),g.unpriced===g.ids.length?'—':usd(g.plannedUSD)
  ]));
  const runs=inPanel('CI and test runs','Projected spend over the selected horizon. Each run is already included in its environment.');
  inTable(runs,['Account','Project','Pipeline','Run','Resources','Unpriced','With TTL'],d.governance.runs.map(g=>[g.account,g.project||'—',g.pipeline||'—',g.run,members(g),g.unpriced,g.unpriced===g.ids.length?'—':usd(g.plannedUSD)]),'Add run_id and pipeline tags to your build and test resources.');
}
function tagsView(d,link){
  const s=d.governance;
  for(const [title,rows] of [['Policy coverage by account',s.accounts],['Coverage by team',s.teams]]){
    const panel=inPanel(title,'Score is the share of resources that meet all rules. Cost uses the '+insightQuery.get('range')+' forecast for priced resources.');
    inTable(panel,['Cloud','Account','Team','Passing','Score','Unpriced','Cost outside policy'],rows.map(x=>{
      const meter=el('div',null,'in-meter'),bar=el('progress');
      bar.max=x.total;bar.value=x.passing;bar.setAttribute('aria-label','Tag coverage');
      meter.append(bar,el('span',pct(100*x.passing/x.total)));
      return [names[x.cloud],x.account,x.team||'All',x.passing+' / '+x.total,meter,x.unpriced,x.unpriced===x.total?'—':usd(x.noncompliantUSD)];
    }));
  }
  const issues=inPanel('Tags to review','Open a resource to check its direct and inherited tags.');
  inTable(issues,['Resource','Owner','Reasons','Estimate'],s.issues.map(x=>[link(x.id,x.name),x.owner||'Unassigned',x.reasons.join(', '),usd(x.runUSD)]),'No policy violations in this scope.');
}
function usageView(d,link){
  const p=inPanel('VM and database usage','The 95th percentile needs at least 80% of hourly pairs and a recent sample for a recommendation. Confirm peaks, I/O and workload needs before resizing.');
  insightSelect(p,'Lookback','usageDays',[['7','7 days'],['14','14 days'],['30','30 days']]);
  if(!d.usage.some(x=>x.hours))p.append(el('p','No recent samples. Collect metrics and start the dashboard with --usage usage.json.','in-empty'));
  const hours=r=>r.hours+' / '+d.usageDays*24;
  inTable(p,['Resource','Type','Hours','CPU p95','Memory p95','Observation','Candidate','Possible / day'],d.usage.filter(x=>x.kind!=='Disk').map(x=>[
    link(x.id,x.name),x.kind,hours(x),pct(x.cpuP95),pct(x.memoryP95),x.finding,x.target||'—',usd(x.possibleDailyUSD)
  ]));
  const disk=inPanel('Filesystem capacity','Growth compares the average of the first and last 24 hours in percentage points per day. Time to full assumes the same rate of growth.');
  inTable(disk,['Disk','Hours','Used','Growth / day','Time to full','Observation'],d.usage.filter(x=>x.kind==='Disk').map(x=>[
    link(x.id,x.name),hours(x),pct(x.filesystemPct),x.growthPointsPerDay==null?'—':x.growthPointsPerDay.toFixed(2)+' pp',x.daysToFull==null?'—':Math.ceil(x.daysToFull)+' days',x.finding
  ]));
}
function savingsView(d){
  const p=inPanel('Savings after changes','Compare seven full days before and after a recorded change. A bill decrease can also reflect changes in demand. Missing days leave the result unverified.');
  inTable(p,['Action','Day','Account','Service','Expected / week','Before','After','Observed reduction'],d.savings.map(x=>{
    const fmt=n=>localCost(n,x.currency);
    return [x.name,x.day,x.account,x.service,fmt(x.expectedWeekly),fmt(x.before),fmt(x.after),x.observed==null?'Unverified':fmt(x.observed)];
  }),'Track a completed change with --remediations and supply the matching billing history.');
  if(d.resources){
    const review=inPanel('Potential savings','Check retention and dependencies first. Monthly estimates use 730 hours for unused resources or the gp2 to gp3 list price difference. A dash means the saving is unknown.');
    inTable(review,['Resource','Finding','Owner','Daily cost','Possible / month'],d.resources.filter(x=>x.finding).map(x=>[
      columnButton(x.name,()=>showResource(x)),x.finding,x.tags.owner||'Unassigned',x.hourlyUSD==null?'—':usd(x.hourlyUSD*24),usd(x.possibleMonthlyUSD)
    ]),'No resources flagged in this scope.');
  }
}
function coverageView(d){
  const c=d.commitments;
  if(!c){inPanel('Commitment coverage',d.personalOwner?'Account-wide commitments are hidden in personal views.':'Import a Savings Plans or reservation coverage report with --commitments.');return;}
  const p=inPanel('Commitment coverage',(c.demo?'Demo report. ':'')+c.from+' through '+c.through+'. Coverage divides covered usage by eligible usage. Rows with different units stay separate.');
  inTable(p,['Cloud','Account','Type','Service','Covered','Eligible','Coverage'],c.lines.map(x=>[
    names[x.cloud],x.account,x.kind,x.service,localCost(x.covered,x.unit),localCost(x.eligible,x.unit),pct(x.coverage)
  ]));
}
function renderInsights(){
  const d=analysisData;
  const card=$('in-body');
  card.replaceChildren();
  for(const b of document.querySelectorAll('[data-insight]'))b.setAttribute('aria-pressed',b.dataset.insight===insightPage);
  const resourceMap=new Map((d.resources||[]).map(x=>[x.id,x]));
  const link=(id,name)=>resourceMap.has(id)?columnButton(name,()=>showResource(resourceMap.get(id))):name;
  if(d.budget){
    const b=d.budget;
    const p=inPanel('My monthly budget',b.from+' through '+d.through+' · All accounts · USD charges only');
    inMetrics(p,[['Monthly limit',usd(b.limitUSD),d.personalOwner],['Recorded',b.recordedDays?usd(b.recordedUSD):'—',b.recordedDays+' of '+b.expectedDays+' days reported'],['Remaining',usd(b.remainingUSD),b.remainingUSD==null?'Missing billing days':'Based on recorded charges']]);
  }
  if(['tags','groups','usage'].includes(insightPage)&&!d.forecast){
    inPanel('Inventory needed','Start the dashboard with --inventory or --history-dir to analyze your resources.');return;
  }
  switch(insightPage){
    case 'bills':billView(d);break;
    case 'groups':groupView(d,resourceMap);break;
    case 'tags':tagsView(d,link);break;
    case 'usage':usageView(d,link);break;
    case 'savings':savingsView(d);break;
    case 'coverage':coverageView(d);break;
    default:changesView(d,link);
  }
}
