"""Local native ASR adapter for Subtitle Studio."""
from pathlib import Path
import difflib
import json
import os
import re
import subprocess
import time

CACHE=Path(os.environ['LOCALAPPDATA'])/'VoiceTransl-Codex'

def save(path,obj):
    path.parent.mkdir(parents=True,exist_ok=True)
    tmp=path.with_suffix(path.suffix+'.tmp')
    tmp.write_text(json.dumps(obj,ensure_ascii=False,indent=2),encoding='utf-8');tmp.replace(path)


def nonverbal(text,duration,*,film=True):
    clean=re.sub(r'[\s。、，！？!?,.「」『』（）()・…〜～ー—♪♫]','',text)
    if not clean:return True
    if duration>3.5 and set(clean)<=set('あぁアァいぃイィうぅウゥえぇエェおぉオォんンはハふフっッ'):
        return True
    if re.fullmatch(r'([あ-んア-ンー]{1,3})\1{5,}',clean):
        return True
    return film and bool(re.search(r'ご視聴.*ありがとう|チャンネル登録|字幕.*(?:提供|作成)',text))


def normalize(text):
    return re.sub(r'[\W_]+','',text)


def reference_for(row,refs):
    selected=[s for s in refs if s['start']<row['end'] and s['end']>row['start'] and len(normalize(s['text']))>3]
    if any(s['priority']>0 for s in selected):selected=[s for s in selected if s['priority']>0]
    text=' '.join(dict.fromkeys(s['text'] for s in selected))[:210]
    if len(text)>4 and difflib.SequenceMatcher(None,normalize(row['message']),normalize(text)).ratio()<.76:
        return text
    return None


def prepare_part(i,refs,*,run,native,source,total,part,film=True,context_hint='',aligner=False):
    import pysrt
    core_start=i*part;core_end=min(total,(i+1)*part)
    extract_start=max(0,core_start-2);extract_end=min(total,core_end+2)
    stem=f'part-{i:03d}'
    wav=native/(stem+'.wav');prefix=native/(stem+'.native');log=native/(stem+'.asr.log')
    success=native/(stem+'.native-success.json')
    env=os.environ.copy()
    for name in ('GROQ_API_KEY','OPENAI_API_KEY'):env.pop(name,None)
    if not success.exists():
        if not wav.exists():
            temp=wav.with_suffix('.partial.wav')
            subprocess.run(['ffmpeg','-hide_banner','-loglevel','error','-nostdin','-y','-ss',str(extract_start),'-i',str(source),'-t',str(extract_end-extract_start),'-map','0:a:0','-ac','1','-ar','16000','-c:a','pcm_s16le',str(temp)],env=env,check=True)
            temp.replace(wav)
        exe=next((CACHE/'crispasr').rglob('crispasr.exe'))
        args=[str(exe),'--backend','qwen3','--model',str(CACHE/'models'/'qwen3-asr-1.7b-q4_k.gguf'),
              '--cache-dir',str(CACHE/'models'),'--auto-download','--language','ja','--file',str(wav),
              '--output-srt','--output-json','--output-file',str(prefix),'--vad','--vad-model','firered',
              '--vad-threshold','.3','--vad-min-silence-duration-ms','200','--vad-max-speech-duration-s','20',
              '--split-on-punct','--max-new-tokens','192','--frequency-penalty','.8','--threads','4',
              '--require-vad','--gpu-backend','vulkan']
        if context_hint:
            args.extend(['--context',str(context_hint)[:180]])
        start=time.monotonic()
        with log.open('w',encoding='utf-8') as f:result=subprocess.run(args,stdout=f,stderr=subprocess.STDOUT,env=env)
        if result.returncode and 'ErrorOutOfDeviceMemory' in log.read_text(encoding='utf-8',errors='replace'):
            print(stem,'retrying native ASR on CPU after a GPU memory error',flush=True)
            gpu_idx=args.index('--gpu-backend')+1
            args[gpu_idx]='cpu'
            with log.open('a',encoding='utf-8') as f:result=subprocess.run(args,stdout=f,stderr=subprocess.STDOUT,env=env)
        if result.returncode:raise RuntimeError(f'{stem}: native ASR failed with code {result.returncode}; see {log}')
        if not Path(str(prefix)+'.srt').is_file():
            raise RuntimeError(f'{stem}: native ASR did not write SRT; see {log}')
        aligner_model=CACHE/'models'/'qwen3-forced-aligner-0.6b-q4_k.gguf'
        aligned_used=False
        if aligner and aligner_model.is_file():
            try:
                raw_check=pysrt.open(str(prefix)+'.srt',encoding='utf-8')
                if len(raw_check)>0:
                    aligned_prefix=native/(stem+'.aligned')
                    al_args=[str(exe),'--align-only','-am',str(aligner_model),'-f',str(wav),
                             '--text-file',str(prefix)+'.srt','--align-granularity','segment',
                             '--output-srt','--output-file',str(aligned_prefix),'--gpu-backend','vulkan']
                    with log.open('a',encoding='utf-8') as f:
                        al_res=subprocess.run(al_args,stdout=f,stderr=subprocess.STDOUT,env=env,timeout=180)
                    if al_res.returncode and 'ErrorOutOfDeviceMemory' in log.read_text(encoding='utf-8',errors='replace'):
                        al_args[-1]='cpu'
                        with log.open('a',encoding='utf-8') as f:
                            al_res=subprocess.run(al_args,stdout=f,stderr=subprocess.STDOUT,env=env,timeout=180)
                    aligned_srt=Path(str(aligned_prefix)+'.srt')
                    if al_res.returncode==0 and aligned_srt.is_file():
                        aligned_check=pysrt.open(str(aligned_srt),encoding='utf-8')
                        if len(aligned_check)==len(raw_check):
                            aligned_srt.replace(Path(str(prefix)+'.srt'))
                            aligned_used=True
            except Exception:
                pass
        save(success,{'ok':True,'seconds':round(time.monotonic()-start,2),'extract_start':extract_start,'extract_end':extract_end,'word_alignment':aligned_used})
    raw=pysrt.open(str(prefix)+'.srt',encoding='utf-8')
    rows=[];skipped=[]
    for a in raw:
        start=max(core_start,extract_start+a.start.ordinal/1000)
        end=min(core_end,extract_start+a.end.ordinal/1000)
        midpoint=extract_start+(a.start.ordinal+a.end.ordinal)/2000
        text=a.text.strip()
        if not(core_start<=midpoint<core_end) or end<=start:continue
        if nonverbal(text,end-start,film=film):
            skipped.append({'start':start,'end':end,'text':text,'reason':'nonlexical vocalisation/noise, not dialogue'})
            continue
        if rows and start<rows[-1]['end']:start=rows[-1]['end']
        if end<=start:continue
        rows.append({'start':round(start,3),'end':round(end,3),'message':text})
    srt=pysrt.SubRipFile()
    references={}
    for n,row in enumerate(rows,1):
        srt.append(pysrt.SubRipItem(n,pysrt.SubRipTime(milliseconds=round(row['start']*1000)),pysrt.SubRipTime(milliseconds=round(row['end']*1000)),row['message']))
        ref=reference_for(row,refs)
        if ref:references[str(n)]=ref
    srt.save(str(run/(stem+'.ja.srt')),encoding='utf-8')
    save(run/(stem+'.references.json'),references)
    save(run/(stem+'.ready.json'),{'ok':True,'part':i,'start':core_start,'end':core_end,'source_cues':len(rows),'skipped_nonverbal':len(skipped),'skipped':skipped,'rows':rows})
    count=max(1,int((total+part-0.001)//part))
    print(f'ASR {i+1}/{count}: {len(rows)} dialogue cues; {len(skipped)} nonverbal spans omitted',flush=True)
