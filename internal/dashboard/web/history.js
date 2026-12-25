'use strict';

// Calendar keys stay in UTC. A missing key is not a zero-cost day.
function dateKeys(start, end) {
  const keys = [];
  const until = Date.parse(end);
  for (let t = Date.parse(start); t <= until; t += 86400000) keys.push(new Date(t).toISOString().slice(0,10));
  return keys;
}

function dailyTotals(lines) {
  const totals = new Map();
  for (const l of lines) {
    for (const [key,value] of Object.entries(l.daily)) totals.set(key,(totals.get(key) ?? 0)+value);
  }
  return totals;
}

function summarize(keys, totals, monthly) {
  let total = 0, days = 0, peak = null;
  const points = [];
  for (const key of keys) {
    const label = monthly ? key.slice(0,7) : key;
    if (points.at(-1)?.label !== label) points.push({label, amount:null, days:0, length:0});
    const point = points.at(-1);
    point.length++;
    if (!totals.has(key)) continue;
    const amount = totals.get(key);
    total += amount;
    days++;
    if (!peak || amount > peak.amount) peak = {amount,key};
    point.amount = (point.amount ?? 0)+amount;
    point.days++;
  }
  return {amount:days ? total : null, days, peak, points, complete:days === keys.length};
}

function comparison(current,previous) {
  const valid = current.complete && previous.complete && current.days > 0 && previous.days > 0;
  const delta = valid ? current.amount - previous.amount : null;
  const percent = valid && previous.amount > 0 ? 100*delta/previous.amount : null;
  return {delta,percent};
}

let currentKeys, previousKeys, currentSpend, previousSpend;
let breakdownSort = 'current', descending = true, groupLimit = 10, rowsByDimension;
const percentText = value => value == null ? '—' : new Intl.NumberFormat('en-US',
  {maximumFractionDigits:1,signDisplay:'exceptZero'}).format(value) + '%';
const deltaText = value => value == null ? '—' : (value >= .005 ? '+' : '') + money(value);
const changeClass = value => value == null || Math.abs(value) < .005 ? '' : value > 0 ? 'increase' : 'decrease';
const pointDate = p => data.monthly ? new Date(p.label+'-01').toLocaleDateString('en-GB',
  {month:'short',year:'numeric',timeZone:'UTC'}) : date(p.label,true);
const pointValue = p => p.amount == null ? 'No data' :
  money(p.amount) + (p.days < p.length ? ' (' + p.days + '/' + p.length + ' days)' : '');
const dateRange = keys => date(keys[0],true) + ' – ' + date(keys.at(-1),true);

function renderHistory() {
  currentKeys = dateKeys(data.from,data.through);
  previousKeys = dateKeys(data.previous,new Date(Date.parse(data.from)-day).toISOString());
  const totals = dailyTotals(visible);
  const cur = currentSpend = summarize(currentKeys,totals,data.monthly);
  const prev = previousSpend = summarize(previousKeys,totals,data.monthly);
  const {delta,percent} = comparison(cur,prev);
  const missing = summarize(currentKeys,dailyTotals(visible.filter(l => !l.owner)),false).amount ?? 0;
  $('net').textContent = money(cur.amount);
  $('change').className = changeClass(delta);
  $('change').textContent = delta == null ? 'Comparison unavailable' :
    (percent == null ? deltaText(delta) : percentText(percent)) + ' vs previous';
  $('daily-avg').textContent = cur.days ? money(cur.amount/cur.days) : '—';
  $('observed').textContent = cur.days + ' of ' + currentKeys.length + ' days recorded';
  $('peak').textContent = money(cur.peak?.amount);
  $('peak-date').textContent = cur.peak ? date(cur.peak.key,true) : 'No charges recorded';
  $('unassigned').textContent = cur.days ? money(missing) : '—';
  $('owner-share').textContent = cur.amount > 0 && missing >= 0 && missing <= cur.amount ?
    (missing/cur.amount*100).toFixed(1) + '% of net spend' : 'Groups without an owner';
  $('trend-title').textContent = data.monthly ? 'Monthly spend' : 'Daily spend';
  $('current-period').textContent = dateRange(currentKeys);
  $('previous-period').textContent = dateRange(previousKeys);
  $('compare').disabled = !prev.days;
  $('gaps').hidden = cur.complete && prev.complete && !data.sources.some(s => s.status !== 'ok');
  $('gaps').textContent = 'Recorded days in the selected period ' + cur.days + '/' + currentKeys.length +
    ', previous period ' + prev.days + '/' + previousKeys.length +
    '. Totals include available charges only. Changes require full daily coverage in both periods.';
  $('timeline').setAttribute('aria-label',data.monthly ? 'Inspect monthly charges' : 'Inspect daily charges');
  drawTimeline();
  updateBreakdown();
}

// Draw separate runs, including isolated single points, so unsynced days
// are never connected across a gap. Signed credits can fall below zero.
function runs(points,x,y) {
  const paths = [];
  let path;
  points.forEach((point,i) => {
    if (point.amount == null) { path = null; return; }
    if (!path) { path = []; paths.push(path); }
    path.push([x(i),y(point.amount)]);
  });
  return paths;
}

function trace(paths,graph,color,base,previous = false) {
  for (const path of paths) {
    const d = 'M' + path.map(p => p.join(' ')).join(' L');
    if (base != null) graph.append(svg('path',{d:d + ' V'+base+' H'+path[0][0]+' Z',fill:'url(#trend-fill)'}));
    if (path.length === 1) graph.append(svg('circle',{cx:path[0][0],cy:path[0][1],r:2.7,fill:color}));
    else graph.append(svg('path',{d,fill:'none',stroke:color,'stroke-linejoin':'round',
      'stroke-width':previous ? 2 : 2.5,'stroke-dasharray':previous ? '5 5' : 'none'}));
  }
}

function alternativeChart(root,mode){
  root.replaceChildren();
  root.removeAttribute('role');
  root.tabIndex=0;
  for(const k of ['aria-valuemax','aria-valuemin','aria-valuenow','aria-valuetext'])root.removeAttribute(k);
  root.onpointermove=root.onpointerdown=root.onpointerleave=root.onfocus=root.onblur=root.onkeydown=null;
  const title={area:'Spend by service',waterfall:'Change by service',heat:'Daily spend heatmap'}[mode];
  $('trend-title').textContent=title;
  root.setAttribute('aria-label',title);
  if(mode==='heat'){
    $('hint').textContent='Darker cells indicate higher daily charges. Credits are shown in purple.';
    const grid=el('div',null,'heat-grid'),totals=dailyTotals(visible);
    const highest=Math.max(0,...currentKeys.map(k=>totals.get(k)??0));
    for(const label of ['Mon','Tue','Wed','Thu','Fri','Sat','Sun'])grid.append(el('b',label));
    currentKeys.forEach((key,i)=>{
      const n=totals.get(key), cell=el('span',date(key));
      const label=date(key,true)+' · '+(n==null?'No data':money(n));
      cell.setAttribute('aria-label',label);cell.title=label;
      if(!i)cell.style.gridColumnStart=(new Date(key).getUTCDay()+6)%7+1;
      const ratio=highest?Math.max(0,n||0)/highest:0;
      cell.style.background=n==null?'#edf2f8':n<0?'#e6def9':'hsl(173 65% '+(95-70*ratio)+'%)';
      cell.style.color=ratio>.66?'white':'#13263c';
      cell.onclick=()=>{$('hint').textContent=label;};
      grid.append(cell);
    });
    root.append(grid);return;
  }
  const items=grouped(visible,l=>l.service||'All services').map(([name,lines])=>{
    const all=dailyTotals(lines), current=summarize(currentKeys,all,data.monthly), previous=summarize(previousKeys,all,data.monthly);
    return {name,current,change:(current.amount||0)-(previous.amount||0)};
  });
  const width=940,h=255;
  const graph=svg('svg',{viewBox:'0 0 '+width+' '+h,class:'alt-svg',role:'img','aria-label':title});
  if(mode==='waterfall'){
    $('hint').textContent='Each step shows the difference in recorded service totals. Green means lower spend.';
    if(!currentSpend.complete||!previousSpend.complete){root.append(el('p','Two complete periods are needed for this comparison.'));return;}
    items.sort((a,b)=>Math.abs(b.change)-Math.abs(a.change));
    const steps=items.slice(0,5);
    if(items.length>5)steps.push({name:'Other',change:sum(items.slice(5),'change')});
    let level=previousSpend.amount;
    const bars=[{name:'Previous',start:0,end:level,total:true}];
    for(const s of steps){bars.push({name:s.name,start:level,end:level+s.change});level+=s.change;}
    bars.push({name:'Current',start:0,end:currentSpend.amount,total:true});
    const low=Math.min(0,...bars.map(b=>b.end)),high=Math.max(0,...bars.map(b=>b.end));
    const y=v=>202-(v-low)/(high-low||1)*170, cell=width/bars.length;
    bars.forEach((b,i)=>{
      const x=cell*i+cell*.5, top=y(Math.max(b.start,b.end)),n=b.end-b.start;
      const label=b.total?money(n):deltaText(n);
      if(i>0)graph.append(svg('line',{x1:x-cell*.68,x2:x-cell*.32,y1:y(bars[i-1].end),y2:y(bars[i-1].end),stroke:'#586b7f','stroke-dasharray':'3 3'}));
      const rect=svg('rect',{x:x-cell*.32,y:top,width:cell*.64,height:Math.max(1,Math.abs(y(b.end)-y(b.start))),fill:b.total?'#113d47':n>0?'#b86722':'#00796e'});
      rect.append(svg('title',{},b.name+' · '+label));graph.append(rect);
      graph.append(svg('text',{x,y:top-7,'text-anchor':'middle'},label),svg('text',{x,y:230,'text-anchor':'middle'},b.name.length>15?b.name.slice(0,14)+'…':b.name));
    });
  }else{
    $('hint').textContent='Stacked net charges for the selected period. See the breakdown for service totals.';
    if(!currentSpend.complete||items.some(s=>s.current.points.some(p=>p.amount<0))){
      root.append(el('p','Use Trend to see missing days or services with negative net charges.'));return;
    }
    items.sort((a,b)=>b.current.amount-a.current.amount);
    const legend=el('div',null,'area-legend');
    const points=currentSpend.points,high=Math.max(.01,...points.map(p=>p.amount));
    const x=i=>60+860*i/(points.length-1),y=v=>215-v/high*195,base=points.map(()=>0);
    const colors=['#125562','#198879','#5caea0','#65579c','#758ad4','#c17b29','#8595a5'];
    const groups=items.slice(0,6);
    if(items.length>6)groups.push({name:'Other',current:{points:points.map((_,i)=>({amount:items.slice(6).reduce((t,l)=>t+(l.current.points[i].amount||0),0)}))}});
    groups.forEach((item,j)=>{
      const before=base.map((v,i)=>[x(i),y(v)]).reverse();
      const after=base.map((v,i)=>{base[i]+=item.current.points[i].amount||0;return [x(i),y(base[i])];});
      const path=svg('polygon',{points:[...after,...before].map(p=>p.join(',')).join(' '),fill:colors[j]});
      path.append(svg('title',{},item.name));graph.append(path);
      const l=el('span',item.name);l.style.borderColor=colors[j];legend.append(l);
    });
    for(let i=0;i<=4;i++){
      const n=high*i/4, idx=Math.round(i*(points.length-1)/4);
      graph.append(svg('text',{x:50,y:y(n)+4,'text-anchor':'end'},new Intl.NumberFormat('en-US',{notation:'compact'}).format(n)));
      graph.append(svg('text',{x:x(idx),y:240,'text-anchor':i===4?'end':i?'middle':'start'},data.monthly?pointDate(points[idx]):date(points[idx].label)));
    }
    root.append(legend);
  }
  root.append(graph);
}

function drawTimeline() {
  const root = $('timeline');
  const mode=$('graph-kind').value;
  root.classList.toggle('alt-chart',mode!=='line');
  $('compare').parentElement.hidden=mode!=='line';
  if (!currentSpend || $('history').hidden) return;
  if(mode!=='line')return alternativeChart(root,mode);
  $('trend-title').textContent=data.monthly?'Monthly spend':'Daily spend';
  $('hint').textContent='Tap, hover or use the arrow keys for exact amounts.';
  root.setAttribute('aria-label',data.monthly?'Inspect monthly charges':'Inspect daily charges');
  root.setAttribute('aria-valuemin','1');
  const width = root.clientWidth, height = root.clientHeight;
  if (!width || !height || !currentSpend) return;
  const current = currentSpend.points, previous = previousSpend.points, n = current.length;
  const compare = $('compare').checked && !$('compare').disabled;
  const values = [...current,...(compare ? previous : [])].map(p => p.amount).filter(v => v != null);
  root.replaceChildren();
  if (!values.length) {
    root.append(el('p','No charges in this period. Try another date or enable the previous period.'));
    root.removeAttribute('role');
    root.tabIndex = -1;
    root.onpointermove = root.onkeydown = root.onfocus = root.onpointerdown = null;
    return;
  }
  root.setAttribute('role','slider');
  root.tabIndex = 0;
  const axis = new Intl.NumberFormat('en-US',{notation:'compact',maximumFractionDigits:2});
  const min = Math.min(0,...values), max = Math.max(0,...values);
  const rough = (max-min || 1)/5;
  const unit = 10**Math.floor(Math.log10(rough));
  const step = Math.ceil(rough/unit)*unit;
  const low = Math.floor(min/step)*step, high = Math.ceil(max/step)*step || (min < 0 ? 0 : step);
  const left = Math.max(38,Math.max(axis.format(low).length,axis.format(high).length)*8+15);
  const right = width-14, bottom = height-32;
  const x = i => left + (right-left)*i/(n-1);
  const y = v => 12 + (high-v)/(high-low)*(bottom-12);
  const graph = svg('svg',{viewBox:'0 0 '+width+' '+height,'aria-hidden':'true'});
  const defs = svg('defs',{});
  const gradient = svg('linearGradient',{id:'trend-fill',x1:0,y1:0,x2:0,y2:1});
  gradient.append(svg('stop',{offset:0,'stop-color':'#00796e','stop-opacity':'.19'}),
    svg('stop',{offset:1,'stop-color':'#00796e','stop-opacity':'.015'}));
  defs.append(gradient);
  graph.append(defs);
  for (let i=0;i<=Math.round((high-low)/step);i++) {
    const value = low+i*step, row = y(value);
    graph.append(svg('line',{x1:left,x2:right,y1:row,y2:row,stroke:'#dee5eb','stroke-dasharray':value?'3 4':'none'}));
    graph.append(svg('text',{x:left-10,y:row+4,'text-anchor':'end'},axis.format(value)));
  }
  const ticks = Math.min(n-1,Math.max(1,Math.floor((right-left)/(data.monthly ? 102 : 94))));
  for (let i=0;i<=ticks;i++) {
    const index = Math.round(i*(n-1)/ticks), point = current[index];
    graph.append(svg('text',{x:x(index),y:height-5,'text-anchor':i===0?'start':i===ticks?'end':'middle'},
      data.monthly ? pointDate(point) : date(point.label)));
  }
  if (compare) trace(runs(previous,x,y),graph,'#7166b6',null,true);
  trace(runs(current,x,y),graph,'#00796e',y(0));
  current.forEach((p,i) => {
    if (p.amount != null && (n<=12 || i===n-1)) graph.append(svg('circle',
      {cx:x(i),cy:y(p.amount),r:3.6,fill:'white',stroke:'#00796e','stroke-width':2.4}));
  });
  const focus = svg('g',{});
  graph.append(focus);
  const tip = el('div',null,'trend-tip');
  tip.hidden = true;
  root.append(graph,tip);
  let index = n-1;
  root.setAttribute('aria-valuemax',n);
  function inspect(i,show = true) {
    index = Math.max(0,Math.min(n-1,i));
    focus.replaceChildren();
    tip.replaceChildren();
    const px = x(index), texts = [];
    focus.append(svg('line',{x1:px,x2:px,y1:8,y2:bottom,stroke:'#586b7f','stroke-dasharray':'3 3'}));
    for (const items of compare ? [current,previous] : [current]) {
      const p = items[index];
      if (p.amount != null) focus.append(svg('circle',{cx:px,cy:y(p.amount),r:4.8,stroke:'white','stroke-width':2,
        fill:items===current?'#00796e':'#7166b6'}));
      const text = pointDate(p)+' · '+pointValue(p);
      texts.push(text);
      tip.append(el('div',text));
    }
    root.setAttribute('aria-valuenow',index+1);
    root.setAttribute('aria-valuetext',texts.join(', '));
    tip.hidden = !show;
    if (!show) {focus.replaceChildren(); return;}
    tip.style.left = Math.max(0,Math.min(width-tip.offsetWidth,px + (px>width/2 ? -tip.offsetWidth-12 : 12)))+'px';
  }
  inspect(index,root.matches(':focus-visible'));
  root.onfocus = () => inspect(index);
  root.onblur = () => inspect(index,false);
  root.onpointerleave = () => inspect(index,root.matches(':focus-visible'));
  root.onpointermove = root.onpointerdown = event => inspect(Math.round(
    (event.clientX-root.getBoundingClientRect().left-left)*(n-1)/(right-left)));
  root.onkeydown = event => {
    const next = {ArrowLeft:index-1,ArrowDown:index-1,ArrowRight:index+1,ArrowUp:index+1,Home:0,End:n-1}[event.key];
    if (next == null) return;
    event.preventDefault();
    inspect(next);
  };
}

function updateBreakdown() {
  const key = $('dimension').value;
  const grouped = new Map();
  for (const line of visible) {
    const name = line[key];
    if (!grouped.has(name)) grouped.set(name,[]);
    grouped.get(name).push(line);
  }
  $('dimension-name').textContent = $('dimension').selectedOptions[0].text;
  rowsByDimension = Array.from(grouped,([keyValue,lines]) => {
    const name = key==='cloud' ? names[keyValue] || keyValue : keyValue || (key==='owner'?'Unassigned':'No project');
    const totals = dailyTotals(lines);
    const cur = summarize(currentKeys,totals,data.monthly);
    const prev = summarize(previousKeys,totals,data.monthly);
    return {name,points:cur.points,current:cur.amount,previous:prev.amount,...comparison(cur,prev)};
  });
  groupLimit = 10;
  renderBreakdown();
}

function sparkline(points) {
  const graph = svg('svg',{viewBox:'0 0 108 30','aria-hidden':'true',class:'spark'});
  const amounts = points.map(p => p.amount).filter(v => v != null);
  if (!amounts.length) return el('span','—');
  const low = Math.min(...amounts), high = Math.max(...amounts);
  const paths = runs(points,i => 3+102*i/(points.length-1),v => high===low ? 15 : 26-22*(v-low)/(high-low));
  trace(paths,graph,'#00796e');
  return graph;
}

function renderBreakdown() {
  const body = $('breakdown-rows');
  body.replaceChildren();
  rowsByDimension.sort((a,b) => {
    const x=a[breakdownSort], y=b[breakdownSort];
    if (x==null || y==null) return Number(x==null)-Number(y==null);
    return (descending ? y-x : x-y) || a.name.localeCompare(b.name);
  });
  for (const button of document.querySelectorAll('[data-metric]')) {
    if (breakdownSort===button.dataset.metric) button.parentNode.setAttribute('aria-sort',descending?'descending':'ascending');
    else button.parentNode.removeAttribute('aria-sort');
  }
  for (const row of rowsByDimension.slice(0,groupLimit)) {
    const tr = el('tr');
    const spark = el('td');
    spark.append(sparkline(row.points));
    tr.append(el('td',row.name),spark);
    for (const [label,text,cls] of [
      ['Net spend',money(row.current),''],['Previous',money(row.previous),''],
      ['Change',deltaText(row.delta),changeClass(row.delta)],['Change %',percentText(row.percent),changeClass(row.delta)]
    ]) {
      const cell = el('td',text,'num '+cls);
      cell.dataset.label = label;
      tr.append(cell);
    }
    body.append(tr);
  }
  $('show-more').hidden = groupLimit>=rowsByDimension.length;
  $('show-more').textContent = 'Show more ('+Math.max(0,rowsByDimension.length-groupLimit)+' remaining)';
}

function viewHistoryData() {
  modal(data.monthly?'Monthly charges':'Daily charges',[],
    'Net charges in '+$('currency').value+' include credits. All dates use UTC. A dash means no record was available. Changes require records for every day in both periods.');
  $('detail').classList.add('wide');
  const table = el('table'), head = table.createTHead().insertRow();
  for (const t of ['Period','Spend','Previous period','Spend']) head.append(el('th',t));
  const body = table.createTBody();
  currentSpend.points.forEach((p,i) => {
    const q = previousSpend.points[i], row = body.insertRow();
    row.append(el('td',pointDate(p)),el('td',p.amount==null?'—':pointValue(p)),
      el('td',pointDate(q)),el('td',q.amount==null?'—':pointValue(q)));
  });
  const wrap = el('div',null,'table-scroll');
  wrap.append(table);
  $('detail-body').append(wrap);
}

function initHistory() {
  $('graph-kind').onchange=drawTimeline;
  $('through').max = new Date(Date.now()-day).toISOString().slice(0,10);
  $('through').min = '0003-01-01';
  const setEnd = end => {
    customEnd = end;
    $('latest').hidden = !customEnd;
    load(true);
  };
  $('through').onchange = () => {
    if ($('through').reportValidity()) setEnd($('through').value);
  };
  $('latest').onclick = () => setEnd('');
  for (const button of document.querySelectorAll('[data-span]')) {
    button.onclick = () => {
      span = button.dataset.span;
      for (const other of document.querySelectorAll('[data-span]')) other.setAttribute('aria-pressed',other===button);
      load(true);
    };
  }
  $('dimension').onchange = updateBreakdown;
  $('compare').onchange = drawTimeline;
  $('view-days').onclick = viewHistoryData;
  $('show-more').onclick = () => { groupLimit+=20; renderBreakdown(); };
  for (const button of document.querySelectorAll('[data-metric]')) {
    button.onclick = () => {
      descending = breakdownSort!==button.dataset.metric || !descending;
      breakdownSort = button.dataset.metric;
      renderBreakdown();
    };
  }
  new ResizeObserver(() => { if (!$('history').hidden) drawTimeline(); }).observe($('timeline'));
}
