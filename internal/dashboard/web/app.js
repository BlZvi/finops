'use strict';
const $ = id => document.getElementById(id);
const names = {aws: 'AWS', gcp: 'GCP', azure: 'Azure'};
const labels = {active: 'Active', soon: 'Expiring soon', expired: 'Expired', infinite: 'No expiry', invalid: 'Invalid TTL', missing: 'No TTL', inactive: 'Inactive'};
const day = 86400000;
const pageSize = 15;
let data, tab = 'all', sort = 'actual', ascending = false, page = 0, visible = [];
let formatter;
let trends = false, request, span = '30d', customEnd = '';
const money = n => n == null ? '—' : formatter.format(n);
const date = (d, year = false) => new Date(d).toLocaleDateString('en-GB', {day:'numeric', month:'short', year:year ? 'numeric' : undefined, timeZone:'UTC'});
const owner = l => l.owner || 'Unassigned';
const sum = (items, field) => items.reduce((n,l) => n + (l[field] || 0), 0);
const plural = (n, word) => n + ' ' + word + (n === 1 ? '' : 's');
const el = (name, text, cls) => {
  const node = document.createElement(name);
  if (text != null) node.textContent = text;
  if (cls) node.className = cls;
  return node;
};

function message(text, alert = false) {
  $('message').textContent = text;
  $('message').hidden = !text;
  $('message').classList.toggle('alert', alert);
}

function options(id, values, all, label = v => v) {
  const select = $(id);
  const previous = select.value;
  select.replaceChildren();
  if (all) select.add(new Option(all,''));
  for (const v of values) select.add(new Option(label(v),v));
  if (values.includes(previous)) select.value = previous;
}

function filters() {
  const currencies = Array.from(new Set(data.lines.map(l => l.currency))).sort();
  options('currency',currencies,null);
  if (!data.currency && currencies.includes('USD')) $('currency').value = 'USD';
  setScope();
}
function setScope() {
  const currency = $('currency').value;
  try {
    formatter = new Intl.NumberFormat('en-US',{style:'currency',currency,maximumFractionDigits:2});
  } catch {
    const f = new Intl.NumberFormat('en-US',{maximumFractionDigits:2});
    formatter = {format:v => currency + ' ' + f.format(v)};
  }
  const scoped = data.lines.filter(l => l.currency === currency);
  const clouds = Array.from(new Set(scoped.map(l => l.cloud))).sort();
  options('cloud', clouds, 'All clouds', cloud => names[cloud] || cloud);
  const cloud = scoped.filter(l => !$('cloud').value || l.cloud === $('cloud').value);
  options('account',Array.from(new Set(cloud.map(l => l.account))).sort(),'All accounts');
  const lines = cloud.filter(l => !$('account').value || l.account === $('account').value);
  // Prefix the key so an empty owner can be selected explicitly.
  const owners = Array.from(new Set(lines.map(l => ':' + l.owner))).sort();
  options('owner', owners, 'All owners', v => v.slice(1) || 'Unassigned');
  const owned = lines.filter(l => !$('owner').value || ':' + l.owner === $('owner').value);
  const projects = Array.from(new Set(owned.map(l => ':' + l.project))).sort();
  options('project', projects, 'All project tags', v => v.slice(1) || 'No project');
  visible = owned.filter(l => !$('project').value || ':' + l.project === $('project').value);
  page = 0;
  if (trends) renderHistory();
  else render();
}

async function load(reset = false) {
  request?.abort();
  const controller = request = new AbortController();
  if (reset) {
    data = null;
    $('history').hidden = $('report').hidden = $('filters').hidden = $('sources').hidden = true;
    $('date').textContent = '';
  }
  $('refresh').disabled = true;
  message('Loading cost data…');
  try {
    const path = trends ? '/api/history?' + new URLSearchParams({range:span,through:customEnd}) : '/api/allocations';
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(20000)]);
    const res = await fetch(path,{cache:'no-store',signal});
    if (!res.ok) throw Error('Data unavailable');
    const report = await res.json();
    if (controller.signal.aborted) return;
    report.currency = $('currency').value;
    data = report;
    $('mode').hidden = !data.demo && !data.csv;
    $('mode').textContent = data.csv ? 'Local CSV' : 'Demo data';
    $('date').textContent = trends ? date(data.from,true) + ' – ' + date(data.through,true) + ' UTC' :
      'As of ' + date(data.asOf,true) + ' · 00:00 UTC';
    if (trends) $('through').value = data.through;
    $('sources').hidden = !data.sources.length;
    $('sources').textContent = plural(data.sources.length,'source');
    const hasData = data.lines.length > 0;
    $('filters').hidden = !hasData;
    $('report').hidden = trends || !hasData;
    $('history').hidden = !trends || !hasData;
    const warning = data.sources.some(s => s.status !== 'ok');
    if (hasData) {
      filters();
      message(warning ? 'Some sources are incomplete or out of date. Open Sources to check the last sync.' : '', warning);
    } else {
      const hint = trends ? 'No charges in either period. Try a different end date or range.' :
        'No charges in the last seven complete days. Open Billing trends to explore older charges.';
      message(data.sources.length || data.demo || data.csv ? hint + (warning ? ' Check Sources for sync status.' : '') :
        'No billing sources yet. Configure an allocation reader or load a daily billing CSV.', warning);
    }
  } catch {
    if (controller.signal.aborted) return;
    message(data ? 'Refresh failed. Showing the previous result. Check the database and retry.' :
      'Could not load costs. Check the database and migrations, then retry.', true);
    const retry = el('button','Retry');
    retry.onclick = () => load();
    $('message').append(retry);
  } finally {
    if (!controller.signal.aborted) $('refresh').disabled = false;
  }
}

function render() {
  const estimated = visible.filter(l => l.remaining != null);
  const expired = visible.filter(l => l.status === 'expired');
  $('billed').textContent = money(sum(visible,'actual'));
  $('period').textContent = date(data.from) + ' – ' + date(Date.parse(data.asOf)-day) + ' · 7 days';
  $('remaining').textContent = estimated.length ? money(sum(estimated,'remaining')) : '—';
  $('coverage').textContent = plural(estimated.filter(l => l.remaining > 0).length,'active group') +
    (estimated.length < visible.length ? ' · ' + (visible.length-estimated.length) + ' without estimate' : '');
  $('overrun').textContent = money(sum(expired,'afterExpiry'));
  $('expired').textContent = expired.length ? plural(expired.length,'expired group') + ' · Last 7 days' : 'No expired groups';
  const totals = new Map();
  for (const l of estimated) {
    if (l.remaining > 0) totals.set(l.owner,(totals.get(l.owner) || 0) + l.remaining);
  }
  const ranking = Array.from(totals).sort((a,b) => b[1]-a[1]);
  $('owner-total').textContent = ranking.length > 5 ? 'Top 5 of ' + ranking.length : '';
  $('owners').replaceChildren();
  if (!ranking.length) $('owners').append(el('p','No projected spend in this selection.'));
  for (const [key,value] of ranking.slice(0,5)) {
    const name = key || 'Unassigned';
    const b = el('button',null,'person');
    b.setAttribute('aria-label', ($('owner').value ? 'Clear owner filter for ' : 'Filter by ') + name + ', ' + money(value));
    const initials = name.split(/\s+/).slice(0,2).map(w => w[0]).join('').toUpperCase();
    const meter = el('span',null,'meter');
    const progress = el('progress');
    progress.setAttribute('aria-hidden','true');
    progress.max = ranking[0][1];
    progress.value = value;
    meter.append(el('span',name),progress);
    b.append(el('span',initials,'initials'),meter,el('b',money(value)));
    b.onclick = () => {
      $('owner').value = $('owner').value ? '' : ':' + key;
      setScope();
      $('owner').focus();
    };
    $('owners').append(b);
  }
  chart();
  table();
}

function svg(name, attrs, text) {
  const node = document.createElementNS('http://www.w3.org/2000/svg',name);
  for (const [k,v] of Object.entries(attrs)) node.setAttribute(k,v);
  if (text != null) node.textContent = text;
  return node;
}

// The area under the staircase is the estimate through each exact expiry.
function chart() {
  const root = $('chart');
  const tip = $('chart-tip');
  tip.hidden = true;
  root.replaceChildren();
  const active = visible.filter(l => l.remaining > 0);
  if (!active.length) { root.append(el('p','No active groups with a valid TTL.')); return; }
  const events = new Map();
  for (const l of active) events.set(l.daysLeft,(events.get(l.daysLeft)||0) + l.daily);
  const drops = Array.from(events).sort((a,b) => a[0]-b[0]);
  const horizon = Math.max(7,Math.ceil(drops.at(-1)[0]));
  const width = root.clientWidth, height = root.clientHeight;
  const maximum = sum(active,'daily');
  const unit = Math.pow(10,Math.floor(Math.log10(maximum/4)));
  const step = Math.ceil(maximum/4/unit)*unit;
  const axis = new Intl.NumberFormat('en-US',{notation:'compact',maximumFractionDigits:2});
  const left = Math.min(86,Math.max(40,axis.format(step*4).length*8+12)), bottom = height-28;
  const x = t => left+t/horizon*(width-left-16);
  const y = v => bottom - v/(4*step)*(bottom-14);
  const stamp = t => Date.parse(data.asOf) + day*t;
  const graph = svg('svg',{viewBox:'0 0 '+width+' '+height,role:'group','aria-label':'Daily spend in '+$('currency').value+' until expiry'});
  const defs = svg('defs',{});
  const gradient = svg('linearGradient',{id:'area',x1:'0',x2:'0',y1:'0',y2:'1'});
  gradient.append(svg('stop',{offset:0,'stop-color':'#58d1b9','stop-opacity':'.37'}),svg('stop',{offset:1,'stop-color':'#58d1b9','stop-opacity':'.05'}));
  defs.append(gradient); graph.append(defs);
  for (let i=0;i<=4;i++) {
    const row = y(i*step);
    graph.append(svg('line',{x1:left,x2:width-16,y1:row,y2:row,stroke:'#dce5e9','stroke-dasharray':i?'3 4':'none'}));
    graph.append(svg('text',{x:left-10,y:row+4,'text-anchor':'end'},axis.format(i*step)));
  }
  const ticks = Math.min(horizon,Math.max(2,Math.floor((width-left)/84)));
  for (let i=0;i<=ticks;i++) {
    const t = Math.round(i*horizon/ticks);
    graph.append(svg('text',{x:x(t),y:height-4,'text-anchor':i===ticks?'end':i?'middle':'start'},i?date(stamp(t)):'Today'));
  }
  let rate = maximum, start = 0;
  let path = 'M'+x(0)+' '+y(rate);
  const marks = [], targets = [];
  for (const [t,drop] of drops) {
    const label = date(stamp(start),true)+' · '+money(rate)+'/day';
    const target = svg('rect',{x:x(start),y:8,width:x(t)-x(start),height:bottom-8,fill:'transparent',tabindex:0,role:'img','aria-label':label});
    target.onpointerenter = target.onfocus = () => { tip.textContent = label; tip.hidden = false; };
    target.onpointerleave = target.onblur = () => { tip.hidden = true; };
    targets.push(target);
    marks.push(svg('circle',{cx:x(t),cy:y(rate),r:3.4,fill:'white',stroke:'#00796e','stroke-width':2}));
    rate = Math.max(0,rate-drop);
    path += ' H'+x(t)+' V'+y(rate);
    start = t;
  }
  graph.append(svg('path',{d:path+' H'+x(horizon)+' V'+bottom+' H'+left+' Z',fill:'url(#area)'}));
  graph.append(svg('path',{d:path+' H'+x(horizon),fill:'none',stroke:'#00796e','stroke-width':2.6,'stroke-linejoin':'round'}));
  graph.append(...marks,...targets);
  root.append(graph);
}

function table() {
  const q = $('search').value.trim().toLowerCase();
  const matches = visible.filter(l => {
    if (tab === 'issues') {
      if (l.owner && l.project && !['missing','invalid'].includes(l.status)) return false;
    } else if (tab !== 'all' && l.status !== tab) return false;
    return [l.project, owner(l), l.account, l.cloud, l.ttl, ...Object.keys(l.services || {})].some(s => s.toLowerCase().includes(q));
  });
  matches.sort((a,b) => {
    const x = a[sort], y = b[sort];
    if (x == null || y == null) return Number(x == null) - Number(y == null);
    return (ascending ? 1 : -1)*(x > y ? 1 : x < y ? -1 : 0);
  });
  for (const b of document.querySelectorAll('[data-sort]')) {
    if (sort === b.dataset.sort) b.parentNode.setAttribute('aria-sort',ascending?'ascending':'descending');
    else b.parentNode.removeAttribute('aria-sort');
  }
  $('count').textContent = matches.length;
  $('empty').hidden = matches.length !== 0;
  $('rows').replaceChildren();
  const offset = page*pageSize;
  for (const l of matches.slice(offset,offset+pageSize)) {
    const row = el('tr');
    const link = el('button',l.project || 'No project','project');
    link.onclick = () => details(l);
    const project = el('td');
    project.append(link);
    const badge = el('td');
    badge.append(el('span',labels[l.status],'badge '+l.status));
    const billed = el('td',money(l.actual),'num'), remaining = el('td',money(l.remaining),'num');
    billed.dataset.label = 'Billed';
    remaining.dataset.label = 'Remaining';
    row.append(project,el('td',owner(l)),el('td',names[l.cloud] || l.cloud,'cloud '+l.cloud),
      el('td',l.expiry ? date(l.expiry,true) : '—'),badge,billed,remaining);
    $('rows').append(row);
  }
  $('pager').hidden = matches.length <= pageSize;
  $('range').textContent = (offset+1)+'–'+Math.min(offset+pageSize,matches.length)+' of '+matches.length;
  $('prev').disabled = page === 0;
  $('next').disabled = offset+pageSize >= matches.length;
}

function modal(title, pairs, ...notes) {
  $('detail').classList.remove('wide');
  $('detail-title').textContent = title;
  const body = $('detail-body');
  body.replaceChildren();
  if (pairs.length) {
    const list = el('dl');
    for (const [key,value] of pairs) list.append(el('dt',key),el('dd',value));
    body.append(list);
  }
  for (const text of notes) body.append(el('p',text));
  $('detail').showModal();
}
function details(l) {
  const note = l.status === 'inactive' ? 'No recent charges in the last two complete days. The remaining estimate is paused.' :
    l.status === 'infinite' ? 'This workload has no planned end date. Use a fixed time range to estimate its cost.' :
    l.remaining == null ? 'Set a valid TTL to estimate remaining spend.' :
    l.status === 'expired' ? 'The TTL has passed. Check for resources still generating charges.' :
    money(l.daily)+' per day × '+Number(l.daysLeft.toFixed(3))+' days to expiry. Estimates use unrounded amounts.';
  modal(l.project || 'No project', [
    ['Owner',owner(l)], [names[l.cloud]+' account',l.account], ['TTL tag',l.ttl || 'Missing'],
    ['Expiry',l.expiry || '—'],['First billed',date(l.first,true)],['Last billed',date(l.last,true)],
    ['Billed spend',money(l.actual)],['Remaining',money(l.remaining)],['After expiry',money(l.afterExpiry)],
    ...Object.entries(l.services || {}).sort((a,b)=>b[1]-a[1]).map(([name,cost])=>['Billed · '+name,money(cost)])
  ],note,...(l.relative ? ['Duration starts on the first recorded billing day for this group.'] : []));
}

$('explain').onclick = () => modal('How cost is estimated',[],
  'Each group shares a cloud, account, currency, owner, project and TTL. The daily rate uses the last seven complete UTC days, starting later for new groups.',
  'Remaining cost multiplies that rate by the time to expiry. A date expires at midnight UTC. A duration starts on the first recorded billing day for the group.',
  'Missing or invalid TTLs and groups with no charges in the past two days have no forward estimate. Credits reduce spend. Future costs never go below zero.',
  'Billed after expiry includes only complete days starting at or after the TTL. The dashboard does not stop resources.');
$('sources').onclick = () => modal('Billing sources',data.sources.map(s => [s.name, s.status + (s.updated ? ' · '+new Date(s.updated).toLocaleString() : '')]),'Last completed data refresh for each connection. Check sync logs for failures.');
$('close').onclick = () => $('detail').close();
$('refresh').onclick = () => ['#resources','#insights'].includes(location.hash) ? showView() : load();
for (const id of ['currency','cloud','account','owner','project']) $(id).onchange = setScope;
$('search').oninput = () => { page = 0; table(); };
for (const b of document.querySelectorAll('[data-tab]')) {
  b.onclick = () => {
    tab = b.dataset.tab;
    for (const item of document.querySelectorAll('[data-tab]')) item.setAttribute('aria-pressed',item === b);
    page = 0;
    table();
  };
}
for (const b of document.querySelectorAll('[data-sort]')) {
  b.onclick = () => {
    ascending = sort === b.dataset.sort ? !ascending : b.dataset.sort === 'expiry';
    sort = b.dataset.sort;
    page = 0;
    table();
  };
}
$('clear').onclick = () => {
  $('search').value = $('cloud').value = $('account').value = $('owner').value = $('project').value = '';
  document.querySelector('[data-tab=all]').click();
  setScope();
  $('search').focus();
};
$('prev').onclick = () => { page--; table(); };
$('next').onclick = () => { page++; table(); };
new ResizeObserver(() => { if (!$('report').hidden) chart(); }).observe($('chart'));
function showView() {
  const resources = location.hash === '#resources';
  const insights = location.hash === '#insights';
  cancelInsights();
  $('insights').hidden = !insights;
  request?.abort();
  cancelFleet();
  $('fleet').hidden = true;
  $('refresh').disabled = false;
  trends = location.hash !== '#expiry';
  $('history-controls').hidden = !trends || resources || insights;
  const title = insights ? 'Cost insights' : resources ? 'Resource explorer' : trends ? 'Billing trends' : 'Cost to expiry';
  document.title = title + ' · FinOps';
  $('view-title').textContent = title;
  for (const a of document.querySelectorAll('nav a')) {
    if (a.id === (insights ? 'insights-link' : resources ? 'resources-link' : trends ? 'trends-link' : 'expiry-link')) a.setAttribute('aria-current','page');
    else a.removeAttribute('aria-current');
  }
  if (resources || insights) {
    $('history').hidden = $('report').hidden = $('filters').hidden = $('sources').hidden = $('mode').hidden = true;
    $('date').textContent = '';
    if (insights) loadInsights();
    else loadFleet();
  } else load(true);
}
window.addEventListener('hashchange',showView);
initHistory();
initFleet();
initInsights();
if (!location.hash && document.body.dataset.home === 'resources') {
  window.history.replaceState(null, '', '#resources');
}
showView();
