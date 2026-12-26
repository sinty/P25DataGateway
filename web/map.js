// SPDX-License-Identifier: GPL-2.0-or-later
'use strict';
// Web Mercator canvas. Only the visible raster tiles are requested, and
// only after a separate opt-in for this visit to the map.
const radioMap=(()=>{
 const colours=['#087562','#295dba','#a0417b','#9d5314','#6645aa','#03758d'];
 const clamp=(n,a,b)=>Math.max(a,Math.min(n,b));
 const wrap=x=>x-Math.floor(x+.5);
 const cache=new Map();
 let samples=null,rows=[],canvas,observer,selected=0,lines=true,tiles=false,manual=false,lang='';
 let cx=.5,cy=.5,z=15,drag,frame=0,hits=[],picked=null;
 function reset(){
  observer?.disconnect();
  cancelAnimationFrame(frame);frame=0;
  if(canvas)canvas.closest('.track-card')?.remove();
  canvas=null;cache.clear();samples=null;rows=[];selected=0;manual=false;tiles=false;lines=true;drag=null;hits=[];picked=null;
 }
 function project(p){
  const phi=clamp(p.latitude,-85.05112878,85.05112878)*Math.PI/180;
  return {x:.5+p.longitude/360,y:.5-Math.asinh(Math.tan(phi))/(2*Math.PI),at:p.Received,gap:p.Break};
 }
 function visible(){return rows.filter(r=>r.path.length&&(!selected||r.id===selected))}
 function fit(w,h){
  const points=visible().flatMap(r=>lines?r.path:r.path.slice(-1));
  if(!points.length)return;
  const anchor=points[0].x,x=points.map(p=>anchor+wrap(p.x-anchor)),y=points.map(p=>p.y);
  const a=Math.min(...x),b=Math.max(...x),c=Math.min(...y),d=Math.max(...y);
  cx=(a+b)/2;cy=(c+d)/2;
  z=clamp(Math.floor(Math.log2(Math.min((w-105)/(b-a),(h-150)/(d-c))/256)),1,17);
 }
 function redraw(){
  if(!frame&&canvas)frame=requestAnimationFrame(()=>{frame=0;paint()});
 }
 function background(ctx,w,h,scale){
  ctx.fillStyle='#edf4f2';ctx.fillRect(0,0,w,h);
  const left=cx*scale-w/2,top=cy*scale-h/2;
  ctx.strokeStyle='#d2e3df';ctx.beginPath();
  for(let x=-(left%64);x<w;x+=64){ctx.moveTo(x,0);ctx.lineTo(x,h)}
  for(let y=-(top%64);y<h;y+=64){ctx.moveTo(0,y);ctx.lineTo(w,y)}
  ctx.stroke();
  if(!tiles)return;
  const n=2**z,keys=new Set();
  let failed=false;
  for(let i=Math.floor(left/256);i<(left+w)/256;i++){
   for(let j=Math.max(0,Math.floor(top/256));j<Math.min(n,(top+h)/256);j++){
    const key=z+'/'+((i%n+n)%n)+'/'+j;
    keys.add(key);
    let im=cache.get(key);
    if(!im){
     im=new Image();
     im.referrerPolicy='origin';
     im.onload=im.onerror=redraw;
     cache.set(key,im);
     im.src='https://tile.openstreetmap.org/'+key+'.png';
    }
    if(im.complete&&im.naturalWidth)ctx.drawImage(im,Math.round(i*256-left),Math.round(j*256-top),256,256);
    else if(im.complete)failed=true;
   }
  }
  for(const key of cache.keys())if(!keys.has(key))cache.delete(key);
  $('#track-fail').hidden=!failed;
 }
 function paint(){
  if(!canvas?.isConnected)return;
  const w=canvas.clientWidth,h=canvas.clientHeight,ratio=Math.min(devicePixelRatio||1,2);
  if(w<120||h<160)return;
  if(!manual)fit(w,h);
  canvas.width=w*ratio;canvas.height=h*ratio;
  const ctx=canvas.getContext('2d'),scale=256*2**z;
  ctx.scale(ratio,ratio);
  background(ctx,w,h,scale);
  const dot=(x,y,r,c)=>{
   ctx.fillStyle=c;ctx.beginPath();ctx.arc(x,y,r,0,Math.PI*2);ctx.fill();
  };
  ctx.lineJoin=ctx.lineCap='round';
  const labels=[];
  hits=[];
  for(const r of visible()){
   const pts=r.path.map(p=>({x:w/2+scale*wrap(p.x-cx),y:h/2+scale*(p.y-cy),gap:p.gap}));
   if(lines){
    ctx.beginPath();
    pts.forEach(({x,y,gap},i)=>{
     if(!i||gap||Math.abs(x-pts[i-1].x)>scale/2)ctx.moveTo(x,y);
     else ctx.lineTo(x,y);
    });
    ctx.lineWidth=6;ctx.strokeStyle='#ffffffdf';ctx.stroke();
    ctx.lineWidth=3;ctx.strokeStyle=r.colour;ctx.stroke();
    for(const p of pts){dot(p.x,p.y,3.8,'white');dot(p.x,p.y,2.4,r.colour)}
   }
   const {x,y}=pts.at(-1),colour=r.stale?'#667982':r.colour;
   r.path.forEach((p,i)=>{
    if(lines||i===pts.length-1)hits.push({...pts[i],at:p.at,id:r.id,name:r.name});
   });
   dot(x,y,17,colour+'29');dot(x,y,10,'white');dot(x,y,7,colour);dot(x,y,2,'white');
   if(x>=0&&x<w&&y>=0&&y<h)labels.push({x,y,colour,name:r.name});
  }
  ctx.font='600 13px system-ui';ctx.textBaseline='middle';
  const boxes=[];
  for(const {x,y,colour,name} of labels){
   const width=ctx.measureText(name).width+18,left=clamp(x-width/2,5,w-width-5);
   let top=y>47?y-44:y+15;
   while(boxes.some(b=>Math.abs(b.top-top)<27&&left<b.right&&left+width>b.left))top-=28;
   if(top<0)continue;
   boxes.push({left,right:left+width,top});
   ctx.fillStyle=colour;ctx.beginPath();ctx.roundRect(left,top,width,24,6);ctx.fill();
   ctx.fillStyle='white';ctx.fillText(name,left+9,top+12);
  }
  const hit=hits.find(p=>p.id===picked?.id&&p.at===picked.at);
  if(hit){
   ctx.strokeStyle='#172629';ctx.lineWidth=2;ctx.beginPath();ctx.arc(hit.x,hit.y,11,0,Math.PI*2);ctx.stroke();
   $('#track-selected').textContent=hit.name+' · '+time(hit.at,true);
  }else picked=null;
  $('#track-selected').hidden=!hit;
  const mpp=40075016.69/Math.cosh(Math.PI*(1-2*cy))/scale;
  const step=10**Math.floor(Math.log10(85*mpp));
  const dist=step*[5,2,1].find(v=>v*step<=85*mpp);
  ctx.fillStyle='#fffffff2';ctx.fillRect(9,h-48,100,39);
  ctx.fillStyle='#193331';ctx.font='600 12px system-ui';
  ctx.fillText(dist>=1000?dist/1000+' '+t('trackKm'):dist+' '+t('trackM'),17,h-33);
  ctx.fillRect(17,h-20,dist/mpp,2);
 }
 function zoom(by){
  z=clamp(z+by,1,19);manual=true;redraw();
 }
 function mount(){
  observer?.disconnect();lang=language;
  $('#content').innerHTML=`<section class="card track-card">
    <div class="head"><h2>${t('trackHour')}</h2><div class="filters">
     <button id="track-lines" class="small">${t('trackToggle')}</button>
     <button id="track-tiles" class="small">OpenStreetMap</button>
    </div></div>
    <div class="track-stage">
     <canvas id="track-canvas" aria-label="${t('map')}"></canvas>
     <div class="track-tools">
      <button id="track-in" aria-label="${t('trackIn')}">+</button>
      <button id="track-out" aria-label="${t('trackOut')}">−</button>
      <button id="track-fit" title="${t('trackFit')}" aria-label="${t('trackFit')}">${icon('pin')}</button>
     </div>
     <span id="track-fail" hidden>${t('trackUnavailable')}</span>
     <span id="track-selected" role="status" hidden></span>
     <span id="track-credit" hidden>© <a href="https://www.openstreetmap.org/copyright" target="_blank" rel="noopener noreferrer">OpenStreetMap</a> contributors</span>
     <span id="track-grid">${t('trackGrid')}</span>
    </div>
    <div class="body">
     <div id="track-list" class="filters"></div>
     <p class="hint">${t('trackInfo')}</p><p class="hint">${t('trackMemory')}</p>
    </div></section>`;
  canvas=$('#track-canvas');
  observer=new ResizeObserver(redraw);observer.observe(canvas);
  $('#track-in').onclick=()=>zoom(1);
  $('#track-out').onclick=()=>zoom(-1);
  $('#track-fit').onclick=()=>{manual=false;redraw()};
  $('#track-lines').onclick=()=>{lines=!lines;manual=false;render()};
  $('#track-tiles').onclick=()=>{
   if(tiles){tiles=false;cache.clear();render();return}
   dialog(t('trackLayer'),t('trackPrivacy'),t('confirm'),async()=>{
    if(page==='map'&&canvas){tiles=true;render()}
   });
  };
  $('#track-list').onclick=e=>{
   const button=e.target.closest('button');
   if(button){selected=Number(button.dataset.radio);manual=false;render()}
  };
  canvas.onwheel=e=>{e.preventDefault();zoom(e.deltaY>0?-1:1)};
  canvas.onpointerdown=e=>{
   if(!e.isPrimary)return;
   canvas.setPointerCapture(e.pointerId);
   drag={x:e.clientX,y:e.clientY,cx,cy};
  };
  canvas.onpointermove=e=>{
   if(!drag||!canvas.hasPointerCapture(e.pointerId))return;
   if(Math.hypot(drag.x-e.clientX,drag.y-e.clientY)<5)return;
   drag.moved=true;
   manual=true;
   cx=drag.cx+(drag.x-e.clientX)/(256*2**z);
   cy=clamp(drag.cy+(drag.y-e.clientY)/(256*2**z),0,1);
   redraw();
  };
  canvas.onpointerup=e=>{
   if(!drag||drag.moved||!e.isPrimary)return;
   const bounds=canvas.getBoundingClientRect();
   let best=16;
   picked=null;
   for(const p of hits){
    const distance=Math.hypot(e.clientX-bounds.left-p.x,e.clientY-bounds.top-p.y);
    if(distance<=best){best=distance;picked={id:p.id,at:p.at}}
   }
   redraw();
  };
  canvas.onlostpointercapture=()=>{drag=null};
 }
 function render(){
  if(!samples){$('#content').innerHTML=empty(t('loading'));return}
  rows=data.stations.filter(s=>s.Location).map(s=>{
   const path=(samples[s.ID]||[]).map(project),last=path.at(-1),q=s.LocationSchedule||{};
   const stale=!s.TMS||!data.host||!last||data.now-last.at>Math.max(120,60*q.Minutes+45)||
     !['position','air_ack','queued','sent',''].includes(q.State);
   return {id:s.ID,name:s.Callsign,path,stale,colour:colours[s.ID%colours.length],status:s.LastStatus};
  });
  if(!rows.some(r=>r.path.length)){
   const message=!data.settings.BlockLocation;
   reset();samples={};
   $('#content').innerHTML=card(t('trackHour'),empty(t(message?'trackNone':'trackBlocked'))+
     (message?'<div class="body hint">'+t('trackHint')+'</div>':''));
   return;
  }
  if(!rows.some(r=>r.id===selected&&r.path.length)){selected=0}
  if(!canvas||!canvas.isConnected||lang!==language)mount();
  $('#track-lines').setAttribute('aria-pressed',String(lines));
  $('#track-tiles').setAttribute('aria-pressed',String(tiles));
  $('#track-grid').hidden=tiles;$('#track-credit').hidden=!tiles;$('#track-fail').hidden=true;
  const list=$('#track-list');
  const html=`<button data-radio="0" aria-pressed="${!selected}">${t('trackAll')}</button>`+rows.map(r=>{
   const p=r.path.at(-1);
   return `<button data-radio="${r.id}" aria-pressed="${selected===r.id}" ${p?'':'disabled'}>
    <b>${esc(r.name)} · ${r.id}</b>
    <span>${p?time(p.at)+' · '+t('trackCount',r.path.length):t('noFix')}</span>
    ${r.status?'<span>'+statusName(r.status)+'</span>':''}
   </button>`;
  }).join('');
  if(list.innerHTML!==html)list.innerHTML=html;
  redraw();
 }
 return {reset,render,update(value){samples=value}};
})();
