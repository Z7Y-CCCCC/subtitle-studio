'use strict';

let setupData=null, setupReading=null, setupTimer=0, setupBusy=false;
let dialogOpener, dialogController, dialogBusy=false, removing=false;
let preferred={};
let setupFailed=false;
const setupEl=id=>document.getElementById(id);
const modelFields=['asr','translate'];
const prefKey='subtitle-studio-models-v3';
try {
  preferred=JSON.parse([prefKey,'subtitle-studio-models-v2','subtitle-studio-settings-v1'].map(k=>localStorage.getItem(k)).find(Boolean)||'{}')||{};
}catch{}
function setupShow(id,value){setupEl(id).hidden=!value;}
function setupCopy(id,value){if(setupEl(id).textContent!==value)setupEl(id).textContent=value;}
function modelChoices(key){return [...setupEl(key).options].filter(o=>o.value&&!o.disabled);}
function hasChoice(key,value){return modelChoices(key).some(o=>o.value===value);}
function modelPair(){return Object.fromEntries(modelFields.map(k=>[k,setupEl(k).value]));}
function rememberModels(){try{localStorage.setItem(prefKey,JSON.stringify(preferred));}catch{}}
function readyForJobs(){
  const m=modelPair();
  return !!(setupData?.python && setupData?.ffmpeg && m.asr && m.translate);
}
function syncCloudNotice(){
  const {asr,translate}=modelPair();
  let p='';
  if(asr && translate){
    const remoteASR=asr!=='local';
    const profile=setupData?.profiles.find(x=>x.id===translate);
    const remoteTR=translate!=='bundled' && (!profile || !isLocalURL(profile.url));
    p=remoteASR&&remoteTR?'音频和字幕文本会分别发送到所选云端服务。':remoteASR?'识别服务会接收音频。':remoteTR?'翻译服务只接收识别文本，不接收音频或链接。':'音频和字幕文本均在本机处理。';
    if((remoteASR||remoteTR) && (asr==='openai'||translate==='openai'))p+=' OpenAI API 可能产生费用。';
  }
  setupCopy('privacy',p); setupShow('privacy',!!p);
}
function isLocalURL(value){
  try{const h=new URL(value).hostname;return h==='localhost'||h==='[::1]'||h.startsWith('127.');}catch{return false;}
}

function fillModels(){
  if(!setupData)return;
  const a=setupData;
  const options={
    asr:[['local','Qwen3-ASR · 本机',a.localASR,'未安装'],['groq','Whisper Large v3 · Groq',a.groq,'未配置'],['openai','Whisper-1 · OpenAI',a.openai,'未配置']],
    translate:[['bundled','Qwen2.5 3B · 本机',a.localTR,'未安装'],['groq','GPT-OSS 20B · Groq',a.groq,'未配置'],['openai','GPT-4o mini · OpenAI',a.openai,'未配置'],...a.profiles.map(p=>[p.id,p.name,true,''])],
  };
  for(const k of modelFields){
    const sel=setupEl(k);
    const available=options[k].filter(x=>x[2]);
    const candidate=typeof preferred[k]==='string'?preferred[k]:'';
    const choice=candidate?(available.some(x=>x[0]===candidate)?candidate:''):available[0]?.[0]||'';
    sel.replaceChildren();
    const prompt=new Option(k==='asr'?'尚未配置识别模型':'尚未配置翻译模型','');
    prompt.disabled=true;
    sel.append(prompt);
    for(const [id,label,usable,reason] of options[k]){
      const o=new Option(usable?label:label+'（'+reason+'）',id);
      o.disabled=!usable;
      sel.append(o);
    }
    sel.value=choice;
    sel.disabled=!available.length;
  }
  syncCloudNotice();
}

function renderSetup(){
  const a=setupData;
  if(!a){
    setupShow('setup',setupFailed);
    if(setupFailed){
      setupCopy('setup-kicker','运行环境');
      setupCopy('setup-title','无法读取模型配置');
      setupCopy('setup-copy','请重试；如果仍失败，请重新打开字幕工坊。');
      setupCopy('setup-action','重试');setupEl('setup-action').disabled=false;
      setupEl('setup-action').onclick=()=>refreshSetup();
    }
    return;
  }
  const needModel=!modelPair().asr||!modelPair().translate;
  const active=!a.python||needModel||!a.ffmpeg;
  setupShow('setup',active);
  if(!active)return;
  setupEl('setup-action').disabled=setupBusy||a.installing;
  setupShow('setup-recheck',!a.python||!a.ffmpeg);
  setupEl('setup-recheck').disabled=setupBusy||a.installing;
  setupShow('setup-status',!!a.stage && !a.ffmpeg);
  setupCopy('setup-status',a.stage||'');
  const card=(k,title,copy,action,fn)=>{
    setupCopy('setup-kicker',k);setupCopy('setup-title',title);setupCopy('setup-copy',copy);
    setupCopy('setup-action',action);setupEl('setup-action').onclick=fn;
  };
  if(!a.python){
    card('运行环境','请解压完整版','当前缺少随包提供的运行环境。完整解压 ZIP 后，从解压目录双击 SubtitleStudio.exe。','获取完整版 ↗',()=>openOfficial('download'));
  }else if(a.installing){
    card('一次性准备','正在准备媒体工具','下载完成后会自动校验，之后不用再准备。','准备中…',()=>{});
  }else if(needModel){
    card('首次使用','不用安装本机模型','连接 Groq 即可同时启用日语识别和中文翻译。需要一个 API Key，免费套餐有用量限制。','连接 Groq',()=>openModelDialog('groq',true));
  }else{
    card('一次性准备','准备媒体工具','字幕工坊会下载并校验 FFmpeg（约 114 MB）。完成后粘贴链接即可开始。','准备媒体工具',prepareMedia);
  }
}

async function refreshSetup(){
  if(setupReading)return setupReading;
  setupReading=(async()=>{
    clearTimeout(setupTimer);
    const ctrl=new AbortController(), timeout=setTimeout(()=>ctrl.abort(),6000);
    try{
      setupData=await api('setup',undefined,ctrl.signal);
      setupFailed=false;fillModels();
    }catch{setupFailed=true;}
    finally{clearTimeout(timeout);}
    renderSetup();locks();
    if(setupData?.installing)setupTimer=setTimeout(refreshSetup,1200);
  })();
  try{await setupReading;}finally{setupReading=null;}
}

async function controlSetup(action){
  if(setupBusy)return;
  setupBusy=true;renderSetup();error();
  try{await api(action,{});}
  catch(e){error(e.message);}
  finally{setupBusy=false;await refreshSetup();}
}
function prepareMedia(){controlSetup('prepare-media');}
async function openOfficial(which){
  try{await api('setup-help',{which});}
  catch(e){
    const msg=which==='groq'?'请在浏览器打开 console.groq.com/keys。':which==='openai'?'请在浏览器打开 platform.openai.com/api-keys。':'请在 GitHub 仓库的 Releases 页面下载完整版。';
    if(setupEl('models-dialog').open)dialogError(msg);else error(msg);
  }
}
setupEl('setup-recheck').onclick=()=>controlSetup('setup-recheck');
for(const k of modelFields)setupEl(k).onchange=()=>{
  for(const [key,value] of Object.entries(modelPair()))if(value)preferred[key]=value;
  rememberModels();syncCloudNotice();locks();error();
};

function preferSavedJob(j){
  if(!setupData||!j?.id)return;
  for(const k of modelFields)if(hasChoice(k,j[k]))preferred[k]=j[k];
  fillModels();
}
function dialogError(message=''){
  setupCopy('service-error',message);setupShow('service-error',!!message);
}
function setDialogBusy(busy){
  dialogBusy=busy;
  for(const id of ['service-kind','service-name','service-url','service-model','service-key','service-save','service-remove','service-cancel-remove'])setupEl(id).disabled=busy;
  setupShow('service-wait',busy);
  setupCopy('service-wait',busy?'测试中。只会发送内置样本，不会发送当前任务。':'');
}
function applyServiceChoice(){
  const choice=setupEl('service-kind').value;
  const profile=(setupData?.profiles||[]).find(p=>p.id===choice);
  const custom=choice==='custom'||!!profile;
  const configured=choice==='groq'?setupData?.groq:choice==='openai'?setupData?.openai:!!profile;
  removing=false;
  dialogError();
  setupShow('custom-fields',custom);
  setupShow('service-key-help',!custom);
  setupShow('service-remove',profile||setupData?.[choice+'Stored']);
  setupCopy('service-remove','移除');
  setupShow('service-cancel-remove',false);
  setupShow('service-save',true);
  setupCopy('service-note',choice==='groq'
    ?'一个 Key 同时启用 Whisper 识别和 GPT-OSS 20B 翻译。实际任务会向 Groq 发送音频和识别文本。'
    :choice==='openai'
    ?'一个 Key 启用 Whisper 识别和 GPT-4o mini 翻译。测试及实际任务可能产生 API 费用。'
    :'添加 Ollama、LM Studio 或其他支持 JSON 模式的 OpenAI 兼容接口。仅用于翻译，不发送原始音频。');
  setupCopy('key-label',custom?'API Key（可选）':'API Key');
  setupCopy('service-key-help',choice==='openai'?'获取 OpenAI API Key ↗':'获取 Groq API Key ↗');
  setupEl('service-key').value='';
  setupEl('service-key').placeholder=configured?'留空可使用现有连接':'粘贴你的 API Key';
  setupEl('service-name').value=profile?.name||'';
  setupEl('service-url').value=profile?.url||'';
  setupEl('service-model').value=profile?.model||'';
}
function openModelDialog(kind='groq',fromSetup=false){
  dialogOpener=document.activeElement;
  const select=setupEl('service-kind');
  select.replaceChildren(new Option('Groq · 有免费额度','groq'),new Option('OpenAI','openai'));
  for(const p of setupData?.profiles||[])select.append(new Option(p.name,p.id));
  select.append(new Option('添加 OpenAI 兼容模型…','custom'));
  select.value=kind;
  if(!select.value)select.value='groq';
  const dialog=setupEl('models-dialog');
  dialog.dataset.onboard=String(fromSetup);
  applyServiceChoice();
  dialog.showModal();
  (fromSetup?setupEl('service-key'):select).focus();
}
setupEl('service-kind').onchange=applyServiceChoice;
setupEl('model-manage').onclick=()=>openModelDialog();
setupEl('dialog-close').onclick=()=>setupEl('models-dialog').close();
setupEl('service-key-help').onclick=()=>openOfficial(setupEl('service-kind').value==='openai'?'openai':'groq');
setupEl('models-dialog').addEventListener('close',()=>{
  if(dialogController)dialogController.abort();
  setupEl('service-key').value='';
  if(dialogOpener&&!dialogOpener.closest('[hidden]')&&!dialogOpener.disabled)dialogOpener.focus();
  else setupEl('source').focus();
});
setupEl('service-form').onsubmit=async e=>{
  e.preventDefault();
  if(dialogBusy||removing)return;
  const choice=setupEl('service-kind').value;
  const custom=choice==='custom'||choice.startsWith('custom-');
  const payload={kind:custom?'custom':choice,key:setupEl('service-key').value.trim()};
  if(custom){
    if(choice!=='custom')payload.id=choice;
    for(const id of ['name','url','model']){
      const field=setupEl('service-'+id);
      payload[id]=field.value.trim();
      if(!payload[id]){dialogError('请填写'+field.labels[0].firstElementChild.textContent+'。');field.focus();return;}
    }
  }else if(!payload.key&&!setupData?.[choice]){
    dialogError('请先粘贴 API Key。');setupEl('service-key').focus();return;
  }
  dialogError();setDialogBusy(true);
  const ctrl=new AbortController(), expiry=setTimeout(()=>ctrl.abort(),53000);
  dialogController=ctrl;
  let saved=false;
  try{
    const data=await api('setup-save',payload,ctrl.signal);
    const fromSetup=setupEl('models-dialog').dataset.onboard==='true', current=modelPair();
    if(custom||!fromSetup||!current.translate)preferred.translate=data.id;
    if(!custom&&!current.asr)preferred.asr=data.id;
    rememberModels();
    await refreshSetup();
    saved=true;
  }catch(e){
    if(setupEl('models-dialog').open)dialogError(e.name==='AbortError'?'连接测试超时，请重试。':e.message);
  }finally{
    clearTimeout(expiry);dialogController=null;setDialogBusy(false);
    if(saved&&setupEl('models-dialog').open){
      setupEl('models-dialog').close();
      if(!setupEl('setup').hidden)setupEl('setup-action').focus();else setupEl('source').focus();
    }
  }
};
setupEl('service-remove').onclick=async()=>{
  if(dialogBusy)return;
  if(!removing){
    removing=true;
    const name=setupEl('service-kind').selectedOptions[0].textContent;
    dialogError('移除「'+name+'」？只会清除本机保存的配置，不影响历史任务。');
    setupCopy('service-remove','确认移除');setupShow('service-cancel-remove',true);setupShow('service-save',false);
    return;
  }
  const id=setupEl('service-kind').value;
  try{
    setDialogBusy(true);
    await api('setup-remove',{id});
    for(const k of modelFields)if(preferred[k]===id)delete preferred[k];
    rememberModels();await refreshSetup();setupEl('models-dialog').close();
  }catch(e){dialogError(e.message);}
  finally{setDialogBusy(false);}
};
setupEl('service-cancel-remove').onclick=applyServiceChoice;
