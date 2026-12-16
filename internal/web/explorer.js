(() => {
 const picks=document.querySelectorAll('#extract-form input[name=pick]');
 const zip=document.querySelector('#zip-picks');
 if(zip){
  const refresh=()=>{const n=Array.from(picks).filter(p=>p.checked).length;zip.disabled=!n;zip.textContent=n?'Download selected ZIP ('+n+')':'Download selected ZIP'};
  picks.forEach(p=>p.addEventListener('change',refresh));refresh();
 }
 const guides=document.querySelectorAll('details[data-device]');
 const key='lf-viewer-device';
 try {
  const saved=localStorage.getItem(key);
  document.querySelector('#remember-device').hidden=false;
  guides.forEach(g=>{
   g.open=g.dataset.device===saved;
   g.addEventListener('toggle',()=>{
    try{
     if(g.open){guides.forEach(other=>{if(other!==g)other.open=false});localStorage.setItem(key,g.dataset.device)}
     else if(localStorage.getItem(key)===g.dataset.device)localStorage.removeItem(key);
    }catch{}
   });
  });
 }catch{}
 if(!window.isSecureContext||!navigator.canShare||!navigator.share||!window.crypto?.subtle||!window.File)return;
 const buttons=Array.from(document.querySelectorAll('.prepare-share'));
 const result=document.getElementById('share-result');
 let ready=null, busy=false;
 function reset(){
  ready=null;busy=false;
  buttons.forEach(b=>{b.disabled=false;b.textContent='Prepare to share'});
 }
 for(const b of buttons){
  b.hidden=false;
  b.addEventListener('click',async()=>{
   if(busy)return;
   if(ready?.button===b){
    busy=true;
    try {await navigator.share({files:[ready.file]});result.textContent='Check the destination you selected.'}
    catch(e){result.textContent=e.name==='AbortError'?'Sharing cancelled.':'Sharing unavailable. Use the download instead.'}
    finally {reset()}
    return;
   }
   reset();b.parentElement.after(result);busy=true;buttons.forEach(other=>other.disabled=true);
   result.textContent='Preparing a local copy…';
   try {
    const link=document.getElementById(b.dataset.link);
    const response=await fetch(link.href,{mode:'same-origin',redirect:'error',cache:'no-store',signal:AbortSignal.timeout(30000)});
    if(response.status!==200||!response.headers.get('Content-Disposition')?.startsWith('attachment;')||Number(response.headers.get('Content-Length'))!==Number(b.dataset.size))throw Error();
    const bytes=await response.arrayBuffer();
    const hash=Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256',bytes)),n=>n.toString(16).padStart(2,'0')).join('');
    if(hash!==b.dataset.digest||bytes.byteLength!==Number(b.dataset.size))throw Error();
    const file=new File([bytes],b.dataset.name,{type:'application/octet-stream'});
    if(!navigator.canShare({files:[file]}))throw Error();
    ready={button:b,file};b.textContent='Share .bbl…';
    result.textContent='Choose a trusted destination. Your file may contain identifying data.';
   }catch{result.textContent='Cannot prepare this file for sharing. Use the download instead.'}
   finally {busy=false;buttons.forEach(other=>other.disabled=false)}
  });
 }
 window.addEventListener('pagehide',reset);
})();
