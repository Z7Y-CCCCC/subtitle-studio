"""Windows local URL -> audio-only cache -> Japanese ASR -> Chinese sidecar."""
import json
import math
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
from urllib.parse import urlsplit



DOWNLOADS = Path.home() / 'Downloads'
PART = 600
MAX_DURATION = 8 * 3600
PROTOCOLS = 'http,https,tcp,tls'
FORMATS = 'aac,asf,avi,dash,flac,hls,matroska,mov,mp3,mpeg,mpegts,ogg,wav,webm'
LOCAL_FORMATS = 'aac,asf,avi,flac,matroska,mov,mp3,mpeg,mpegts,ogg,wav,webm'
MEDIA_SUFFIX = {'.aac', '.flac', '.m3u8', '.m4a', '.m4v', '.mkv', '.mov',
                '.mp3', '.mp4', '.mpd', '.ogg', '.opus', '.ts', '.wav', '.webm'}
JOB_RE = re.compile(r'^[0-9a-f]{12}$')
MODEL = 'qwen/qwen3.8-27b'


class JobError(RuntimeError):
    pass


def url_value(value):
    value = value.strip().strip('"').strip("'")
    try:
        parsed = urlsplit(value)
        port = parsed.port
        if (parsed.scheme not in ('http', 'https') or not parsed.hostname or
                parsed.username is not None or parsed.password is not None or
                re.search(r'[\x00-\x20\x7f\\]', value) or port == 0):
            raise ValueError
    except ValueError:
        raise JobError('请输入不带账号密码的 HTTP 或 HTTPS 链接。') from None
    return value


def ensure_ffmpeg_in_path():
    if shutil.which('ffmpeg') and shutil.which('ffprobe'):
        return
    candidates = []
    local = Path(os.environ.get('LOCALAPPDATA', ''))
    user = Path.home()
    if local:
        links = local / 'Microsoft' / 'WinGet' / 'Links'
        if links.is_dir():
            candidates.append(links)
        pkgs = local / 'Microsoft' / 'WinGet' / 'Packages'
        if pkgs.is_dir():
            for exe in pkgs.glob('Gyan.FFmpeg*/*/bin/ffprobe.exe'):
                candidates.append(exe.parent)
            for exe in pkgs.glob('Gyan.FFmpeg*/*/*/bin/ffprobe.exe'):
                candidates.append(exe.parent)
    for d in (user / 'bin', Path(r'C:\ffmpeg\bin'), Path(r'C:\Program Files\ffmpeg\bin')):
        if d.is_dir():
            candidates.append(d)
    current = os.environ.get('PATH', '')
    parts = [p for p in current.split(os.pathsep) if p]
    for cand in candidates:
        s = str(cand)
        if s not in parts and ((cand / 'ffprobe.exe').is_file() or (cand / 'ffmpeg.exe').is_file()):
            parts.insert(0, s)
    os.environ['PATH'] = os.pathsep.join(parts)


ensure_ffmpeg_in_path()


def clean_env():
    return {k: v for k, v in os.environ.items() if k not in ('GROQ_API_KEY', 'OPENAI_API_KEY')}


def capture(args, timeout):
    try:
        return subprocess.run(args, env=clean_env(), capture_output=True,
                              encoding='utf-8', errors='replace', timeout=timeout)
    except subprocess.TimeoutExpired:
        raise JobError('读取媒体超时。检查网络，或换一个有效的直链。') from None


def positive(value):
    try:
        result = float(value)
        return result if math.isfinite(result) and result > 0 else None
    except (ValueError, TypeError):
        return None


def input_flags(source, headers=None):
    flags = ['-protocol_whitelist', PROTOCOLS, '-format_whitelist', FORMATS,
             '-rw_timeout', '20000000']
    if urlsplit(source).scheme == 'https':
        flags.extend(['-tls_verify', '1'])
    # Only non-credential headers used for media negotiation. No browser cookies or auth.
    for name, option in [('user-agent', '-user_agent'), ('referer', '-referer')]:
        value = (headers or {}).get(name)
        if isinstance(value, str) and 0 < len(value) <= 2048 and not re.search(r'[\x00-\x1f\x7f]', value):
            flags.extend([option, value])
    return flags


def probe(source, *, remote=False, headers=None):
    args = ['ffprobe', '-hide_banner', '-v', 'error']
    if remote:
        args += input_flags(source, headers)
    else:
        args += ['-protocol_whitelist','file','-format_whitelist',LOCAL_FORMATS]
    args += ['-show_entries', 'format=duration,start_time:stream=index,codec_type,codec_name,sample_rate,channels,duration,start_time:stream_tags=language',
             '-of', 'json', '-i', str(source)]
    p = capture(args, 50)
    try:
        if p.returncode:
            return None
        return json.loads(p.stdout)
    except ValueError:
        return None


def select_audio(info):
    audio = [s for s in info.get('streams', []) if s.get('codec_type') == 'audio']
    japanese = {'ja', 'jpn', 'japanese'}
    for stream in audio:
        lang = str(stream.get('tags', {}).get('language', '')).lower().split('-')[0]
        if lang in japanese:
            return stream
    return audio[0] if audio else None


def cloudflare_challenge(link):
    import httpx
    try:
        with httpx.Client(timeout=8,follow_redirects=True,max_redirects=5) as client:
            with client.stream('GET',link) as response:
                return response.headers.get('cf-mitigated','').lower() == 'challenge'
    except httpx.HTTPError:
        return False


def check_challenge(link):
    if cloudflare_challenge(link):
        raise JobError('来源返回 Cloudflare 浏览器验证页，程序读不到音轨。请用来源允许的媒体直链，或粘贴本地音频文件路径。')


def resolve_page(link):
    p = capture([sys.executable, '-X', 'utf8', '-m', 'yt_dlp', '--ignore-config',
                 '--no-plugin-dirs', '--no-playlist', '--no-warnings', '--no-download',
                 '--dump-single-json', '--socket-timeout', '15', '--retries', '0',
                 '-f', "bestaudio[language~='(?i)^(ja|jpn)(-|$)']/bestaudio/best", '--', link], 65)
    if p.returncode:
        if re.search(r'(HTTP Error (?:401|403)|login required|sign in|DRM)', p.stderr, re.I):
            raise JobError('来源拒绝访问，或要求登录/受保护。工具不会尝试绕过。')
        if 'No module named yt_dlp' in p.stderr:
            raise JobError('播放页解析器 yt-dlp 未安装；仍可使用媒体直链。')
        raise JobError('未能从此播放页读取音轨；请改用来源允许直接读取的 MP4、M3U8 或音频链接。')
    try:
        result = json.loads(p.stdout)
        if result.get('_type') in ('playlist', 'multi_video') or result.get('is_live'):
            raise JobError('仅支持单个点播文件，不支持直播或播放列表。')
        if result.get('has_drm') is True:
            raise JobError('此媒体受 DRM 保护，不予处理。')
        source = url_value(result['url'])
        headers = {k.lower(): v for k, v in result.get('http_headers', {}).items()}
        return source, headers
    except (KeyError, TypeError, ValueError, AttributeError):
        raise JobError('该播放页没有返回可直读的单个媒体地址。') from None


def resolve(link):
    if Path(urlsplit(link).path).suffix.lower() not in MEDIA_SUFFIX:
        # Metadata-only page resolution first; then fall back to a direct endpoint
        # without a conventional extension, e.g. a signed URL.
        try:
            source, headers = resolve_page(link)
        except JobError as error:
            check_challenge(link)
            if '不会尝试绕过' in str(error) or 'DRM' in str(error):
                raise
            direct = probe(link, remote=True)
            if direct is None:
                raise error from None
            return link, {}, direct
        info = probe(source, remote=True, headers=headers)
    else:
        source, headers = link, {}
        info = probe(source, remote=True, headers=headers)
    if info is None:
        check_challenge(source)
        raise JobError('媒体无法读取。链接可能已过期、访问受限，或不是支持的点播格式。')
    return source, headers, info
