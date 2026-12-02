'use strict';
const $=id=>document.getElementById(id);
const steps=[...$('steps').children];
const modelKeys=['asr','translate'];
const prefKey='subtitle-studio-models-v2';
function syncModels() {
  const a=$('asr').value!=='local', t=$('translate').value!=='bundled';
  $('privacy').textContent=a && t ? '云端服务会接收音频和识别文本，可能产生费用。' : a ? '识别服务会接收音频，可能产生费用。' : t ? '翻译服务仅接收识别文本，可能产生费用。' : '识别与翻译均在本机完成。';
}
function setText(el,value){if(el.textContent!==value)el.textContent=value;}
function show(el,yes){el.hidden=!yes;}
function models(){return Object.fromEntries(modelKeys.map(k=>[k,$(k).value]));}
try {
  const saved=JSON.parse(localStorage.getItem(prefKey)||localStorage.getItem('subtitle-studio-settings-v1')||'{}');
  for(const k of modelKeys)if([...$(k).options].some(o=>o.value===saved?.[k]))$(k).value=saved[k];
}catch{}
for(const k of modelKeys)$(k).onchange=()=>{syncModels();try{localStorage.setItem(prefKey,JSON.stringify(models()));}catch{}};
let initialized=false;
let state=null,last='',connected=false,read=null,pending='',timer,failures=0;
const busy=()=>!!state?.job?.active;
function locks(){
  $('start').disabled=!connected||!!pending||busy();
  $('resume').disabled=!connected||!!pending||busy();
  $('cancel').disabled=!connected||!!pending||state?.job?.stage==='stopping';
  $('folder').disabled=!connected||!!pending;
}
function error(message=''){setText($('form-error'),message);show($('form-error'),!!message);}
async function api(path,body,signal){
  const opt={signal,method:body===undefined?'GET':'POST',headers:{'X-Subtitle-Client':'1'}};
  if(body!==undefined){opt.headers['Content-Type']='application/json';opt.body=JSON.stringify(body);}
  const r=await fetch('/api/'+path,opt), data=await r.json().catch(()=>null);
  if(!r.ok||!data)throw Error(data?.error||'应用暂未响应，请稍后再试。');
  return data;
}
function niceSource(value){
  if(!value || value==='__resume__')return '';
  try{const u=new URL(value);return u.hostname+decodeURIComponent(u.pathname);}catch{return '';}
}
function render({job:j,resume}){
  const exists=!!j.id, complete=j.stage==='done'&&!j.active, stopped=j.stage==='cancelled', bad=j.stage==='error';
  setText($('task-title'),!exists?'任务进度':j.active?'当前任务':'上次任务');
  setText($('task-state'),!exists?'未开始':j.stage==='stopping'?'正在停止':j.active?'处理中':complete?'已完成':bad?'未完成':stopped?'已停止':'待继续');
  $('task-state').dataset.tone=bad?'error':complete?'done':j.active?'active':'idle';
  const source=niceSource(j.source);
  setText($('task-source'),source);show($('task-source'),!!source);$('task-source').title=source;
  setText($('status-text'),j.message||'提交链接后，这里会显示处理进度。');
  steps.forEach((item,i)=>{
    const step=i+1,past=complete||step<j.step, here=!past&&step===j.step;
    const overlaps=past&&step>1&&step<4&&j.step<5;
    item.dataset.state=past?'done':here?(j.active?'current':'paused'):'waiting';
    setText(item.firstElementChild,past&&!overlaps?'✓':String(step));
    setText(item.lastElementChild,past?(overlaps?'已启动':'已完成'):here?(j.active?'进行中':bad?'未完成':'已暂停'):'等待');
    if(here&&j.active)item.setAttribute('aria-current','step');else item.removeAttribute('aria-current');
  });
  const n=Number(j.chunkTotal)||0, c=Math.min(Number(j.committed)||0,n), progress=$('progress');
  progress.max=n||1;progress.value=complete?n||1:c;
  const metrics=[n?(complete?n:c)+' / '+n+' 段已保存':'',complete||!j.active?j.cues?j.cues+' 条字幕':'':''].filter(Boolean);
  setText($('metrics'),metrics.join(' · '));show($('chunk'),!!metrics.length);
  show(progress,n>0);
  show($('task-actions'),exists);show($('resume'),!!resume&&!j.active);
  show($('cancel'),!!j.active);show($('folder'),!j.active&&(j.audio||j.subtitle));
}
const schedule=()=>{clearTimeout(timer);timer=setTimeout(refresh,document.hidden?15000:failures?Math.min(15000,1000*2**Math.min(4,failures-1)):busy()?700:10000);};
async function refresh(){
  clearTimeout(timer);
  if(read||pending)return;
  const request=new AbortController();read=request;
  const timeout=setTimeout(()=>request.abort(),7000);
  try{
    const data=await api('status',undefined,request.signal);
    if(read!==request)return;
    if(!data.job)throw Error('任务状态无效。');
    if(!initialized && data.resume && data.job.id) {
      for(const k of modelKeys)if([...$(k).options].some(o=>o.value===data.job[k]))$(k).value=data.job[k];
      syncModels();
    }
    initialized=true;state=data;connected=true;failures=0;show($('connection'),false);
    const key=JSON.stringify(data);
    if(key!==last){render(data);last=key;}
  }catch{
    if(read!==request)return;
    connected=false;failures++;show($('connection'),true);
  }finally{
    clearTimeout(timeout);
    if(read===request){read=null;locks();schedule();}
  }
}
async function mutate(path,data){
  if(pending||!connected)return;
  clearTimeout(timer);
  if(read){read.abort();read=null;}
  pending=path;locks();error();
  const ctrl=new AbortController(), timeout=setTimeout(()=>ctrl.abort(),20000);
  try{await api(path,data,ctrl.signal);}
  catch(e){error(e.name==='AbortError'?'操作响应超时，请查看任务状态后再试。':e.message);}
  finally{clearTimeout(timeout);pending='';connected=false;locks();await refresh();}
}
$('job-form').onsubmit=e=>{
  e.preventDefault();
  if(busy()||pending||!connected)return;
  const source=$('source').value.trim();
  try{const u=new URL(source);if(!['https:','http:'].includes(u.protocol)||!u.hostname||u.username||u.password)throw Error();}
  catch{error('请粘贴完整的 HTTP 或 HTTPS 播放链接。');$('source').focus();return;}
  mutate('start',{...models(),source});
};
$('resume').onclick=()=>{
  if(!state?.resume?.id||busy())return;
  mutate('start',{...models(),resumeId:state.resume.id});
};
$('cancel').onclick=()=>mutate('cancel',{});
$('folder').onclick=()=>mutate('folder',{});
document.addEventListener('visibilitychange',()=>document.hidden?schedule():refresh());
window.addEventListener('online',refresh);
syncModels();render({job:{}});refresh();
