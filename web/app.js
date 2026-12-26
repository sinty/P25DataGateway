'use strict';
const $ = s => document.querySelector(s);
const esc = s => String(s ?? '').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const icons = {
 grid:'M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z',
 radio:'M9 10V3m-3 7h12v11H6z M9 14h6m-6 3h3 M13 6q2-2 0-4m4 6q4-4 0-8',
 mail:'M3 5h18v14H3z M3 6l9 7 9-7',
 net:'M9 3h6v5H9z M2 16h6v5H2z M16 16h6v5h-6z M12 8v4 M5 16v-4h14v4',
 log:'M2 12h5l3-9 4 18 3-9h5',
 prefs:'M3 6h4m4 0h10M3 12h10m4 0h4M3 18h5m4 0h9M7 4h4v4H7zM13 10h4v4h-4zM8 16h4v4H8z',
 send:'M21 3L3 10l8 3 3 8z M11 13L21 3',
 clock:'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M12 7v5l3 2',
 right:'M5 12h14m-6-6 6 6-6 6',
 close:'M6 6l12 12M6 18 18 6',
 refresh:'M20 5v6h-6M4 19v-6h6M20 11a8 8 0 0 0-14-5M4 13a8 8 0 0 0 14 5',
 plus:'M12 5v14M5 12h14',
 logout:'M10 4H4v16h6M9 12h12m-5-5 5 5-5 5',
 pin:'M19 10q0 5-7 11-7-6-7-11a7 7 0 1 1 14 0M14 10a2 2 0 1 1-4 0 2 2 0 1 1 4 0',
};
function icon(k){return '<svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="'+icons[k]+'"/></svg>'}
document.querySelectorAll('[data-icon]').forEach(e=>e.innerHTML=icon(e.dataset.icon));
document.querySelectorAll('.brand').forEach(e=>e.innerHTML='<svg viewBox="0 0 40 40" fill="none" aria-hidden="true"><path d="M3 17v6m6-12v18m6-24v30m6-25v20m6-15v10m6-7v4" stroke="currentColor" stroke-width="3.5" stroke-linecap="round"/></svg><strong>P25<span>Data Gateway</span></strong>');
// A decorative radio spectrum, never used as a signal measurement.
function artwork(id) {
 let bars='';
 for(let i=0;i<152;i++){
  const h=(4+41*Math.exp(-Math.pow((i-95)/25,2))+11*Math.exp(-Math.pow((i-40)/16,2)))*(0.35+0.65*Math.pow(Math.sin(i*1.713+i*i*.137),2));
  bars+='M'+(i*4)+' '+(74-h)+'v'+(2*h)+'h2.5v-'+(2*h)+'Z';
 }
 return '<svg viewBox="0 0 640 148" preserveAspectRatio="xMaxYMid slice" aria-hidden="true"><defs><linearGradient id="'+id+'"><stop stop-color="#6cf5ba" stop-opacity="0"/><stop offset=".45" stop-color="#69eec8" stop-opacity=".45"/><stop offset=".78" stop-color="#8ffed4"/><stop offset="1" stop-color="#5abbb2" stop-opacity=".25"/></linearGradient><pattern id="grid'+id+'" width="25" height="25" patternUnits="userSpaceOnUse"><path d="M25 0H0V25" fill="none" stroke="#95ffe0" opacity=".14"/></pattern></defs><rect width="100%" height="100%" fill="url(#grid'+id+')"/><g transform="translate(130 0) scale(.85 1)" stroke="url(#'+id+')" stroke-width="2.3" stroke-linecap="round"><path d="M0 74h610" opacity=".35"/><g stroke="none"><path fill="url(#'+id+')" d="'+bars+'"/></g></g></svg>';
}
$('.art').innerHTML=artwork('loginArt');
let routes,states,origins,kinds;
for(const group of document.querySelectorAll('.languages')){
 group.innerHTML='<button type="button" lang="ru" data-language="ru" aria-label="Русский">RU</button>'+
  '<button type="button" lang="en" data-language="en" aria-label="English">EN</button>';
 group.addEventListener('click',e=>{
  const selected=e.target.dataset.language;
  if(selected!=='en'&&selected!=='ru')return;
  try{localStorage.setItem('p25language',selected)}catch{}
  const url=new URL(location.href);
  url.searchParams.set('lang',selected);
  history.replaceState(null,'',url);
  if(selected===language)return;
  language=selected;
  translateLabels();
  $('#loginError').textContent='';
  $('#notice').hidden=true;
  if(!data)return;
  // Preserve unsaved input and the original revision for conflict detection.
  const draft=$('#settings');
  if(draft)draft.remove();
  render();
  if(draft&&dirty){
   $('#settings').dataset.rev=draft.dataset.rev;
   for(const input of draft.querySelectorAll('input,textarea')){
    const next=document.getElementById(input.id);
    if(input.type==='checkbox')next.checked=input.checked;
    else next.value=input.value;
   }
   $('#count').textContent=$('#welcome').value.length+' / 200';
  }
  if(!$('#warning').hidden)refresh();
 });
}
function translateLabels(){
 document.documentElement.lang=language;
 document.querySelectorAll('[data-i18n]').forEach(el=>el.textContent=t(el.dataset.i18n));
 document.querySelectorAll('.languages').forEach(el=>el.setAttribute('aria-label',t('language')));
 document.querySelectorAll('[data-language]').forEach(el=>el.setAttribute('aria-pressed',String(el.dataset.language===language)));
 document.querySelectorAll('.top .icon').forEach(el=>{
  el.title=t(el.dataset.act);
  el.setAttribute('aria-label',el.title);
 });
 $('#key').placeholder=t('keyHint');
 $('nav').setAttribute('aria-label',t('nav'));
 routes={home:[t('home'),'grid'],radios:[t('radios'),'radio'],map:[t('map'),'pin'],messages:[t('messages'),'mail'],aprs:['APRS-IS','net'],events:[t('events'),'log'],settings:[t('settings'),'prefs']};
$('nav').innerHTML=Object.entries(routes).map(([k,[t,i]])=>'<a href="#'+k+'">'+icon(i)+t+'</a>').join('');
 states=Object.fromEntries([
  'queued', 'sending', 'air_ack', 'delivered', 'received',
  'uncertain', 'failed', 'unconfirmed', 'cancelled', 'expired', 'invalid',
  'held', 'aprs_ack', 'aprs_rej', 'aprs_pending', 'superseded', 'registered',
  'tms', 'ars', 'offline', 'restored', 'checking', 'restore_requested',
  'renewed', 'up', 'down', 'saved', 'updated', 'no_tms_response',
  'ars_retry', 'ars_timeout', 'insufficient_accuracy', 'gps_unavailable', 'unsupported_request', 'unsupported_report',
  'radio_error', 'no_position', 'timeout', 'position', 'sent', 'rejected', 'busy',
 ].map(key=>[key,t(key)]));
 origins={api:t('gateway'),service:t('service'),welcome:t('welcome'),radio:t('radio'),echo:t('echo'),'aprs-status':t('aprsStatus'),'aprs-in':t('aprsIn'),'aprs-out':t('aprsOut')};
 kinds={radio:'P25',message:'TMS',link:t('host'),lrrp:'LRRP',settings:t('panel'),position:'GPS'};
}
translateLabels();
let token=sessionStorage.getItem('p25session')||'', data=null, page='', filter='', cursors=[0], mail=null, dirty=false, busy=false, noticeTimer, activity=Date.now();
const time=(t,day=false)=>new Date(t*1000).toLocaleString(language==='ru'?'ru-RU':'en-GB',{...(day?{day:'2-digit',month:'2-digit'}:{}),hour:'2-digit',minute:'2-digit',second:'2-digit'});
const tone=k=>['failed','rejected','aprs_rej','down','invalid','timeout','radio_error'].includes(k)?'bad':['delivered','received','aprs_ack','position'].includes(k)?'good':['expired','cancelled','superseded'].includes(k)?'':'wait';
const chip=(label,t='')=>'<span class="chip '+t+'"><i class="dot"></i>'+esc(label)+'</span>';
const info=(a,b)=>'<div class="detail"><span>'+esc(a)+'</span><b>'+b+'</b></div>';
const head=(name,end='')=>'<div class="head"><h2>'+esc(name)+'</h2>'+end+'</div>';
const card=(title,body,end='')=>'<section class="card">'+head(title,end)+body+'</section>';
const empty=s=>'<div class="empty">'+esc(s)+'</div>';
const station=id=>data.stations.find(s=>s.ID===Number(id));
const link=(k)=>'<a class="btn flat" href="#'+k+'">'+t('viewAll')+' '+icon('right')+'</a>';
function notice(s){clearTimeout(noticeTimer);$('#notice').textContent=s;$('#notice').hidden=false;noticeTimer=setTimeout(()=>$('#notice').hidden=true,4200)}
let statusRadio=0, statusFrames=null, statusLabels={}, rawFrames=false;
function clearSession(msg=''){
 radioMap.reset();
 statusRadio=0;statusFrames=null;statusLabels={};rawFrames=false;
 token='';sessionStorage.removeItem('p25session');data=mail=null;dirty=false;page='';$('#modal').close();$('#inside').replaceChildren();$('#content').replaceChildren();$('#node').replaceChildren();
 $('#login').hidden=false;$('#shell').hidden=true;$('#loginError').textContent=msg;$('#key').value='';$('#key').focus();$('#notice').hidden=true;
}
async function call(path,method='GET',body){
 const key=token;
 const headers={'X-P25-Panel':'1'};
 if(key)headers.Authorization='Bearer '+key;
 if(body)headers['Content-Type']='application/json';
 let r;
 try{r=await fetch('/panel/'+path,{method,headers,body:body?JSON.stringify(body):undefined,credentials:'omit',signal:AbortSignal.timeout(10000)})}
 catch{throw Error(method==='GET'?t('unreachable'):t('noResponse'))}
 if(key!==token)throw Error(t('sessionEnded'));
 if(!r.ok){
  if(r.status===401 && path!=='login')clearSession(t('signInAgain'));
  const msg={400:t('invalidInput'),401:t('badKey'),403:t('badAddress'),404:t('unavailable'),409:path==='settings'?t('staleSettings'):t('notReady'),429:t('rateLimit'),503:t('serviceDown')};
  if(r.status===409&&path==='status-labels')msg[409]=t('stsConflict');
  if(r.status===409&&path.endsWith('/status-query'))msg[409]=t('stsQueryUnavailable');
  if(r.status===409&&path.endsWith('/location-schedule'))msg[409]=t('gpsConflict');
  throw Object.assign(Error(msg[r.status]||t('serverError')+' '+r.status),{status:r.status});
 }
 return r.status===204?null:r.json()
}
function events(max=100){
 const list=(data.events||[]).slice(0,max);
 return list.map(e=>'<div class="event"><time>'+time(e.When)+'</time><i class="dot '+tone(e.State)+'"></i><div>'+esc(kinds[e.Kind]||e.Kind)+(e.Message?' '+t('number')+e.Message:'')+' · '+esc(states[e.State]||e.State)+'</div><span class="mono">'+esc(station(e.Radio)?.Callsign||(e.Radio===2?t('system'):e.Radio||''))+'</span></div>').join('')||empty(t('noEvents'));
}
function statusName(s){
 return s.Label ? esc(s.Label)+' · '+s.Code : 'STATUS '+s.Code;
}
function statusTimeline(){
 if(!statusFrames)return empty(t('loading'));
 if(!statusFrames.length)return empty(t('stsEmpty'));
 const groups=[];
 for(const s of statusFrames){
  const prev=groups.at(-1),delta=prev?prev.oldest-s.Time:0;
  if(!rawFrames&&prev&&prev.Code===s.Code&&prev.Unit===s.Unit&&prev.Target===s.Target&&
      !prev.Queried&&!s.Queried&&prev.ACKQueued===s.ACKQueued&&delta>=0&&delta<=8000){
   prev.count++;prev.oldest=s.Time;
  }else groups.push({...s,oldest:s.Time,count:1});
 }
 return groups.map(s=>`<div class="sts-row">
  <time class="mono">${time(s.Time/1000,true)}</time>
  <div><button class="flat" data-act="sts-edit" data-id="${s.Code}">${statusName(s)}</button>${s.count>1?'<b class="sts-count">×'+s.count+'</b>':''}
  <div class="caption">${t('stsTarget')} ${s.Target} · ${t('stsUnit')} ${s.Unit}</div></div>
  ${s.Queried?chip(t('stsResponse'),'good'):`<span title="${esc(t('stsAckHint'))}">${chip(t(s.ACKQueued?'stsAck':'stsNoAck'),s.ACKQueued?'good':'wait')}</span>`}
 </div>`).join('');
}
function statusQueryBox(){
 const s=station(statusRadio),q=s?.StatusQuery;
 if(!q)return '';
 const label={submitted:'stsSubmitted',queued:'stsAwaiting',answered:'stsAnswered',timeout:'stsTimeout',busy:'stsBusy',rejected:'stsRejected',disconnected:'stsDisconnected',storage_error:'stsStorage'}[q.State];
 const result=label?time(q.Started/1000,true)+' · '+t(label,q.Code):'';
 const line=q.Supported?result||t('stsManual'):t('stsUnsupported');
 const button=q.Supported?`<button class="small primary" data-act="sts-query" data-id="${s.ID}" ${q.RetryAfter?'disabled':''}>${t('stsRequest')}</button>`:'';
 return `<div class="sts-query"><span role="status">${esc(line)}${q.RetryAfter&&q.Supported?'<small>'+t('stsWait',q.RetryAfter)+'</small>':''}</span>${button}</div>`;
}
function statusPanel(){
 if(!data.stations.length)return '';
 const codes=new Set([...Object.keys(statusLabels).map(Number),...(statusFrames||[]).map(s=>s.Code)]);
 const list=Array.from(codes).sort((a,b)=>a-b).map(code=>`<button class="sts-label" data-act="sts-edit" data-id="${code}"><span class="mono">${code}</span><b>${esc(statusLabels[code]||'STATUS '+code)}</b>${icon('right')}</button>`).join('');
 const chooser=data.stations.length>1?`<div class="body"><select id="sts-radio" aria-label="${t('stsSelect')}">${data.stations.map(s=>`<option value="${s.ID}" ${s.ID===statusRadio?'selected':''}>${esc(s.Callsign)} · ${s.ID}</option>`).join('')}</select></div>`:'';
 const title=t('stsHistory')+(data.stations.length===1?' · '+data.stations[0].Callsign:'');
 const toggle='<button class="small" data-act="sts-toggle">'+t(rawFrames?'stsGrouped':'stsRaw')+'</button>';
 const hint='<p class="sts-note">'+t(rawFrames?'stsAckHint':'stsWindow')+'</p>';
 return '<div class="grid sts-grid">'+card(title,chooser+statusQueryBox()+statusTimeline()+hint,toggle)+
  card(t('stsLabels'),'<p class="sts-note">'+t('stsHint')+'</p>'+list,'<button class="small" data-act="sts-edit">'+icon('plus')+t('stsAdd')+'</button>')+'</div>';
}
function editStatus(code){
 const fixed=Number.isInteger(code);
 const labels=statusLabels;
 const body=`<label class="field">${t('stsCode')}<input id="sts-code" type="number" min="0" max="255" required ${fixed?'readonly value="'+code+'"':''}></label>
  <label class="field">${t('stsName')}<input id="sts-name" maxlength="14" autocomplete="off" value="${esc(labels[code]||'')}"></label><p class="hint">${t('stsTip')}</p>`;
 dialog(t('stsLabels'),body,t('save'),async()=>{
  const Code=$('#sts-code').valueAsNumber;
  await call('status-labels','PUT',{Code,Label:$('#sts-name').value.trim(),Previous:labels[Code]||''});
  return t('stsSaved')
 });
 if(!fixed)$('#sts-code').onchange=e=>{$('#sts-name').value=labels[e.target.valueAsNumber]||''};
 $(fixed?'#sts-name':'#sts-code').focus();
}
function radioList(){
 return data.stations.map(s=>`<div class="station">
  <div class="meta"><span class="avatar">${icon('radio')}</span><div><h3>${esc(s.Callsign)}</h3><span class="sub mono">${s.ID}</span></div></div>
  <div><div class="caption">${t('poolIP')}</div><div class="mono">${esc(s.IP||'—')}</div></div>
  <div><div class="caption">${s.Recovering?t('checkingNow'):s.Registered?t('online'):t('notOnline')}</div>${chip('ARS',s.ARS?'good':'')}${chip('TMS',s.TMS?'good':'')}</div>
  <div class="lease"><div class="caption">${t('expires')}</div><time>${s.Expires?time(s.Expires):'—'}</time></div>
  <div class="actions"><button class="small" data-act="radio" data-id="${s.ID}">${t('details')}</button><button class="small" data-act="compose" title="${t('sendTMS')}" aria-label="${t('writeTo')} ${esc(s.Callsign)}" data-id="${s.ID}">${icon('mail')}</button></div>
  ${s.LastStatus?`<div class="sts-last"><span>${t('stsLast')}</span><b>${statusName(s.LastStatus)}</b><time>${time(s.LastStatus.Time/1000,true)}</time></div>`:''}
  ${s.LocationSchedule?.Minutes?pollSummary(s.LocationSchedule):''}
 </div>`).join('')||empty(t('noRadios'));
}
function dashboard(){
 const d=data,p=d.pool,a=d.aprs;
 const label=station(d.node)?.Callsign||'P25';
 const stat=(name,value,i)=>'<div class="stat"><div class="badge">'+icon(i)+'</div><div><small>'+name+'</small><strong>'+value+'</strong></div></div>';
 return `<section class="hero card"><div class="signal"><div class="art">${artwork('mainArt')}</div>
  <div><div class="eyebrow">${t('nodeLabel')} · ${d.node}</div><div class="call">${esc(label)}</div>
  <div class="meta ${d.host?'':'off'}"><i class="dot"></i>MMDVMHost ${d.host?t('connected'):t('disconnected')}</div></div>
 </div><div class="stats">
 ${stat(t('onlineRadios'),d.active+'<span> / '+d.stations.length+'</span>','radio')}
 ${stat(t('tmsReady'),d.ready,'mail')}
 ${stat(t('queued'),d.queued,'clock')}
 ${stat(t('inFlight'),d.inflight,'send')}
 </div></section>
 ${card(t('radios'),radioList(),link('radios'))}
 <div class="grid">
 ${card(t('recent'),events(5),link('events'))}
 ${card(t('network'),'<div class="body">'+info('APRS-IS',chip(a.enabled?a.mode:t('off'),a.online?'good':''))+info(t('aprsCall'),esc(a.login||'—'))+info(t('pool'),p?'<span class="mono">'+esc(p.first)+' – '+esc(p.last)+'</span>':'—')+info(t('reserved'),p?p.reserved+' '+t('of')+' '+p.slots:'—')+'</div>')}
 </div>`
}
function subscriptions(){
 const a=data.aprs;
 return card(t('aprsConnection'),'<div class="body">'+info(t('mode'),chip(a.enabled?a.mode:t('off'),a.online?'good':''))+info(t('loginCall'),esc(a.login||'—'))+'<p class="hint">'+t('aprsHint')+'</p></div>')+
 (a.enabled?data.stations.map(s=>card(s.APRS+' · '+s.ID,'<div class="body">'+['SELF',...(a.groups||[])].map(target=>`<div class="setting"><div><h3>${target==='SELF'?t('direct'):esc(target)}</h3><p>${s.Subscriptions[target]?t('subOn'):t('subOff')}</p></div><button class="small" data-act="sub" data-id="${s.ID}" data-target="${esc(target)}" data-on="${!s.Subscriptions[target]}">${s.Subscriptions[target]?t('disable'):t('enable')}</button></div>`).join('')+'</div>')).join(''):'')
}
function settings(){
 const p=data.settings;
 const toggle=(key,name,hint,disabled=false)=>`<div class="setting"><div><label for="${key}">${name}</label><p>${hint}</p></div><input role="switch" type="checkbox" id="${key}" ${p[key]?'checked':''} ${disabled?'disabled':''}></div>`;
 return `<form id="settings" class="card" data-rev="${data.revision}">${head(t('operation'))}
 <div class="body">
 ${toggle('Echo',t('tmsEcho'),t('echoHint'))}
 ${toggle('Route',t('routing'),t('routingHint'))}
 <div class="setting"><div><label for="hours">${t('queueTTL')}</label><p>${t('ttlHint')}</p></div><input id="hours" type="number" min="1" max="24" required value="${p.QueueHours}"></div>
 ${toggle('BlockAPRS',t('blockAPRS'),t('aprsBlockHint'),!data.aprs.tx)}
 ${toggle('BlockLocation',t('blockGPS'),t('gpsBlockHint'))}
 <label class="field" for="welcome">${t('welcomeTMS')}<textarea rows="3" maxlength="200" id="welcome" placeholder="${t('welcomeEmpty')}">${esc(p.Welcome)}</textarea></label>
 <div class="row"><small>${t('welcomeHint')}</small><small id="count">${p.Welcome.length} / 200</small></div>
 </div><div class="foot"><button type="button" class="flat" data-act="reset">${t('defaults')}</button><button class="primary" type="submit">${t('save')}</button></div></form>
 ${card(t('systemSettings'),'<div class="body">'+info(t('nodeID'),data.node)+info(t('authorisedCount'),data.stations.length)+info(t('motorola'),data.pool?(data.pool.motorola?t('enabled'):t('disabled')):'—')+'<p class="hint">'+t('systemHint')+'</p></div>')}`
}
function messages(){
 const views={'':t('all'),incoming:t('incoming'),outgoing:t('outgoing'),queue:t('queue'),issues:t('issues')};
 const name=id=>id===2?t('gateway'):station(id)?.Callsign||id;
 return '<div class="filters">'+Object.entries(views).map(([v,k])=>`<button class="small" data-act="filter" data-view="${v}" aria-pressed="${v===filter}">${k}</button>`).join('')+'</div><section class="card">'+
 (mail?mail.mail.map(m=>`<article class="mail"><div class="row"><div class="meta"><h3>${esc(name(m.Source))} → ${esc(name(m.Destination))}</h3><span class="mono">${t('number')}${m.ID}</span></div><time>${time(m.Created,true)}</time></div>
 <p>${esc(m.Text)}</p>
 <div class="row"><div class="meta">${chip(states[m.Status]||m.Status,tone(m.Status))}<span class="muted">${esc(origins[m.Origin]||m.Origin)}</span></div>
 ${m.Status==='queued'?'<button class="flat danger" data-act="cancel" data-id="'+m.ID+'">'+t('cancel')+'</button>':''}</div></article>`).join('')||empty(t('noMessages')):empty(t('loading')))+
 ((mail?.more||cursors.length>1)?'<div class="foot"><button class="small" data-act="prev" '+(cursors.length>1?'':'disabled')+'>'+t('newer')+'</button><button class="small" data-act="next" '+(mail?.more?'':'disabled')+'>'+t('older')+'</button></div>':'')+'</section>';
}
function render(){
 const d=data;
 $('#node').innerHTML=t('node')+' '+d.node+'<small>'+esc(d.host?t('hostOnline'):t('down'))+'</small>';
 $('#title').textContent=routes[page][0];
 $('#sync').textContent=t('updatedAt')+' '+time(d.now);
 $('nav').querySelectorAll('a').forEach(a=>a.toggleAttribute('aria-current',a.hash==='#'+page));
 if(page==='map'){radioMap.render();return}
 if(page==='settings' && $('#settings') && (dirty || Number($('#settings').dataset.rev)===d.revision))return;
 const view={home:dashboard,radios:()=>card(t('allowed'),radioList(),'<span class="muted">'+d.active+' '+t('active')+'</span>'),aprs:subscriptions,messages,events:()=>card(t('sinceStart'),events(),'<span class="muted">'+t('upTo100')+'</span>'),settings};
 $('#content').innerHTML=view[page]()+(page==='radios'?statusPanel():'');
}
function route(){
 const key=location.hash.slice(1);
 const next=Object.hasOwn(routes,key)?key:'home';
 if(dirty && next!==page && !confirm(t('leaveDirty'))){history.replaceState(null,'','#'+page);return}
 if(page!==next){
  if(page==='map')radioMap.reset();
  dirty=false;page=next;filter='';cursors=[0];mail=null;statusFrames=null;statusLabels={};
  $('#modal').close();$('#content').replaceChildren();window.scrollTo(0,0);
 }
 if(data)render();
 refresh();
}
let generation=0,queryTimer;
async function refresh(){
 if(!token || document.hidden)return;
 clearTimeout(queryTimer);
 const gen=++generation;
 try{
  const [snapshot,box]=await Promise.all([call('overview'),page==='messages'?call('messages?view='+filter+(cursors.at(-1)?'&before='+cursors.at(-1):'')):null]);
  if(gen!==generation||!token)return;
  if(page==='map'){
   const samples=snapshot.settings.BlockLocation?{}:await call('tracks');
   if(gen!==generation||!token||page!=='map')return;
   radioMap.update(samples);
  }
  if(page==='radios'&&snapshot.stations.length){
   const id=snapshot.stations.find(s=>s.ID===statusRadio)?.ID||snapshot.stations[0].ID;
   const [frames,labels]=await Promise.all([call('radios/'+id+'/statuses'),call('status-labels')]);
   if(gen!==generation||!token)return;
   statusRadio=id;statusFrames=frames;statusLabels=labels;
   const q=snapshot.stations.find(s=>s.ID===id)?.StatusQuery;
   if(q?.RetryAfter)queryTimer=setTimeout(tick,['submitted','queued'].includes(q.State)?1000:2000);
  }
  data=snapshot;mail=box;
  $('#warning').hidden=true;render()
 }catch(e){if(gen===generation && token){if(page==='map')radioMap.reset();$('#warning').textContent=e.message+' '+t('lastData');$('#warning').hidden=false}}
}
function dialog(title,body,ok,run){
 const modal=$('#modal');
 $('#inside').innerHTML='<form id="action">'+head(title,'<button type="button" class="icon small" data-act="close" aria-label="'+t('close')+'">'+icon('close')+'</button>')+
 '<div class="body">'+body+'<p class="error" role="alert"></p></div>'+(ok?'<div class="foot"><button type="button" data-act="close">'+t('dismiss')+'</button><button class="primary" type="submit">'+esc(ok)+'</button></div>':'')+'</form>';
 if(!modal.open)modal.showModal();
 $('#action').onsubmit=async e=>{
  e.preventDefault();if(!run||busy)return;
  busy=true;
  const btn=$('#action button[type=submit]');btn.disabled=true;
  const form=$('#action');
  try{
   const msg=await run();
   if($('#action')===form){modal.close();if(msg)notice(msg)}
   await refresh();
  }catch(err){if(form.isConnected)form.querySelector('.error').textContent=err.message}
  finally{busy=false;btn.disabled=false}
 }
}
function compose(id){
 if(!data.stations.length){notice(t('noRadios'));return}
 dialog(t('compose'),`<label class="field">${t('recipient')}<select id="dest">${data.stations.map(s=>'<option value="'+s.ID+'" '+(s.ID===id?'selected':'')+'>'+esc(s.Callsign)+' · '+s.ID+(s.TMS?'':' · '+t('willQueue'))+'</option>').join('')}</select></label>
 <label class="field">${t('message')}<textarea id="text" maxlength="200" rows="5" required placeholder="${t('enterText')}"></textarea></label>
 <div class="row"><small>${t('unencrypted')}</small><small id="length">0 / 200</small></div>`,t('send'),async()=>{
  const text=$('#text').value;
  if(!text.trim())throw Error(t('emptyText'));
  const result=await call('messages','POST',{Destination:Number($('#dest').value),Text:text});
  return t('tmsQueued',result.id);
 });
 $('#text').oninput=e=>$('#length').textContent=e.target.value.length+' / 200';
 $('#text').focus();
}
function pollSummary(p){
 const result=p.Paused?t('gpsPause'):states[p.State]||'';
 return `<div class="sts-last gps-poll"><span>${t('gpsPoll')}</span><b>${t('gpsPeriod',p.Minutes)}</b><span>${esc(result)} ${p.Received?time(p.Received):''}</span></div>`;
}
function pollDetails(s){
 const p=s.LocationSchedule;
 if(!p||data.settings.BlockLocation&&!p.Minutes)return '';
 const next=p.Paused?t('gpsPause'):p.Next>data.now?time(p.Next,true):t('gpsWait');
 return `<div class="setting"><label>${t('gpsPoll')}</label><button type="button" class="small" data-act="gps-edit" data-id="${s.ID}">${icon('clock')}${p.Minutes?t('gpsPeriod',p.Minutes):t('disabled')}</button></div>`+
   (p.Minutes?info(t('gpsNext'),esc(next)):'');
}
function editPoll(s){
 const previous=s.LocationSchedule.Minutes,blocked=data.settings.BlockLocation;
 const body=`<h3>${esc(s.Callsign)} · ${s.ID}</h3>
  <div class="setting"><label for="gps-enabled">${t('gpsEnable')}</label><input id="gps-enabled" type="checkbox" role="switch" ${previous?'checked':''}></div>
  <label class="field">${t('gpsInterval')}<input type="number" id="gps-minutes" min="1" max="1440" step="1" required value="${previous||5}"></label>
  <p class="hint">${t(blocked?'gpsBlockHint':'gpsPollHint')}</p><p class="hint">${t('gpsWarn')}</p>`;
 dialog(t('gpsPoll'),body,t('save'),async()=>{
  const Minutes=$('#gps-enabled').checked?$('#gps-minutes').valueAsNumber:0;
  await call('radios/'+s.ID+'/location-schedule','PUT',{Minutes,Previous:previous});
  return t('saved');
 });
 const sync=()=>{
  $('#gps-minutes').disabled=blocked||!$('#gps-enabled').checked;
  $('#action button[type=submit]').disabled=blocked&&$('#gps-enabled').checked;
 };
 $('#gps-enabled').onchange=sync;sync();
}
function details(id){
 const s=station(id);
 if(!s)return;
 dialog(s.Callsign+' · '+s.ID,info(t('registration'),chip(s.Recovering?t('checkingNow'):s.Registered?t('online'):t('notOnline'),s.Registered?'good':''))+
 info(t('until'),s.Expires?time(s.Expires,true):'—')+info(t('poolIP'),esc(s.IP||'—'))+info(t('rfIP'),esc(s.RFIP||'—'))+info('APRS',esc(s.APRS))+
 info(t('personal'),s.Subscriptions.SELF?t('onFem'):t('offFem'))+info(t('services'),chip('ARS',s.ARS?'good':'')+' '+chip('TMS',s.TMS?'good':''))+
 (s.Location&&!data.settings.BlockLocation?`<div class="setting"><h3>GPS · LRRP</h3><div class="actions"><button type="button" class="small" data-act="fix" data-id="${id}">${t('status')}</button><button type="button" class="small" data-act="query" data-id="${id}" ${s.TMS?'':'disabled'}>${icon('pin')}${t('request')}</button></div></div><div id="fix" class="hint">${t('fixHint')}</div>`:info(t('gpsRequest'),t('disabled')))+pollDetails(s));
}
async function fix(id,show=false){
 const el=$('#fix');if(!el)return;
 try{
  const result=await call('radios/'+id+'/location');
  el.textContent=(states[result.state]||result.state)+(result.received?' · '+time(result.received):'');
  if(result.point){
   if(show)el.textContent+=' · '+result.point.latitude.toFixed(6)+', '+result.point.longitude.toFixed(6);
   else el.insertAdjacentHTML('beforeend',' <button type="button" class="flat" data-act="point" data-id="'+id+'">'+t('coordinates')+'</button>')
  }
 }catch(e){el.textContent=e.status===404?t('noFix'):e.message}
}
function save(reset){
 const f=$('#settings'),p={};
 for(const k of ['Echo','Route','BlockAPRS','BlockLocation'])p[k]=$('#'+k).checked;
 p.QueueHours=Number($('#hours').value);p.Welcome=$('#welcome').value;
 const changes=reset?data.defaults:p;
 let explanation=t('applyHint');
 if(changes.QueueHours<data.settings.QueueHours)explanation+=' '+t('expireHint',changes.QueueHours);
 if(!changes.BlockAPRS&&data.settings.BlockAPRS&&data.aprs.tx)explanation+=' '+t('enableHint');
 dialog(reset?t('resetAsk'):t('saveAsk'),explanation,t('apply'),async()=>{
  await call('settings','PUT',{Revision:Number(f.dataset.rev),Settings:p,Reset:reset});
  dirty=false;f.remove();return t('applied')
 })
}
document.addEventListener('click',async e=>{
 const b=e.target.closest('button[data-act]');if(!b)return;
 const id=Number(b.dataset.id);
 if(b.dataset.act==='logout'){
  if(dirty&&!confirm(t('logoutAsk')))return;
  const out=call('logout','POST').catch(()=>{});clearSession();await out;return;
 }
 if(b.dataset.act==='refresh'){if(page==='settings'&&!dirty)$('#settings')?.remove();refresh();return}
 if(b.dataset.act==='close'){$('#modal').close();return}
 if(!data)return;
 switch(b.dataset.act){
 case 'sts-toggle':rawFrames=!rawFrames;render();break;
 case 'sts-query':{
  const s=station(id);
  if(!s?.StatusQuery?.Supported||s.StatusQuery.RetryAfter)break;
  dialog(t('stsRequest'),esc(t('stsConfirm',s.Callsign+' · '+s.ID)),t('request'),async()=>{
   await call('radios/'+id+'/status-query','POST');
  });break}
 case 'sts-edit':editStatus(id);break;
 case 'compose':compose(id);break;
 case 'radio':details(id);break;
 case 'gps-edit':editPoll(station(id));break;
 case 'fix':case 'point':await fix(id,b.dataset.act==='point');break;
 case 'query':
  dialog(t('gpsAsk',station(id).Callsign),t('gpsWarn'),t('request'),async()=>{
    await call('radios/'+id+'/location','POST');
    details(id);await fix(id);
  });break;
 case 'cancel':
  dialog(t('cancelAsk',id),t('cancelHint'),t('cancelTMS'),async()=>{await call('messages/'+id,'DELETE');return t('cancelSuccess')});break;
 case 'sub':{
  const on=b.dataset.on==='true',target=b.dataset.target;
  dialog(on?t('subAsk'):t('unsubAsk'),esc(station(id).APRS)+' · '+esc(target==='SELF'?t('direct'):target)+(on?' · '+t('public'):''),t('confirm'),async()=>{
   await call('radios/'+id+'/subscriptions/'+encodeURIComponent(target),on?'PUT':'DELETE');return t('subUpdated')
  });break}
 case 'filter':filter=b.dataset.view;cursors=[0];mail=null;render();refresh();break;
 case 'next':if(mail?.more){cursors.push(mail.mail.at(-1).ID);mail=null;render();refresh()}break;
 case 'prev':if(cursors.length>1){cursors.pop();mail=null;render();refresh()}break;
 case 'reset':save(true);break;
 }
});
document.addEventListener('change',e=>{
 if(e.target.id==='sts-radio'){
  statusRadio=Number(e.target.value);statusFrames=null;render();refresh();
 }
});
document.addEventListener('input',e=>{
 if(e.target.closest('#settings')){dirty=true;$('#count').textContent=$('#welcome').value.length+' / 200'}
});
document.addEventListener('submit',e=>{if(e.target.id==='settings'){e.preventDefault();save(false)}});
function start(){
 activity=Date.now();$('#login').hidden=true;$('#shell').hidden=false;$('#warning').hidden=true;route();
}
$('#auth').onsubmit=async e=>{
 e.preventDefault();const btn=$('#auth button');btn.disabled=true;
 try{
  const res=await call('login','POST',{Key:$('#key').value.trim()});
  $('#key').value='';token=res.session;sessionStorage.setItem('p25session',token);start()
 }catch(err){$('#loginError').textContent=err.message}finally{btn.disabled=false}
};
window.addEventListener('hashchange',()=>{if(token)route()});
window.addEventListener('beforeunload',e=>{if(dirty){e.preventDefault();e.returnValue=true}});
for(const type of ['keydown','pointerdown','scroll'])document.addEventListener(type,()=>activity=Date.now(),{passive:true});
function tick(){
 if(!token)return;
 if(Date.now()-activity>1800000){call('logout','POST').catch(()=>{});clearSession(t('idle'));return}
 if(!busy && !$('#modal').open)refresh()
}
document.addEventListener('visibilitychange',()=>{if(!document.hidden)tick()});
setInterval(tick,10000);
if(token)start();else $('#key').focus();
