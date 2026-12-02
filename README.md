# 字幕工坊 · Windows

把可读取的日语点播音轨转成简体中文字幕。粘贴链接，选择识别与翻译模型，再点击 **生成字幕**。任务按解析、提取、识别、翻译和导出展示进度。关闭窗口后可继续上次未完成的任务；已保存的分段不会重新翻译，未到断点的工作可能需要重做。重新打开也能找到上次完成的任务和输出。

- 支持来源允许程序读取的点播链接或 MP4、M3U8、音频等媒体直链。MissAV 页面能否处理取决于站点是否开放媒体读取；不绕过登录、Cloudflare 验证或 DRM。
- 完成后点 **打开输出目录**，可取 `subtitle.srt`、`subtitle.vtt`、`japanese.srt` 和 `audio.flac`。任务默认保存在 `%LOCALAPPDATA%\SubtitleStudio\jobs`，不会覆盖原视频或旧任务。
- 不含播放器字幕覆盖、浏览器扩展、手机或局域网分享功能。进度是任务状态，不是播放进度。

## 构建与运行

需要 Windows x64、Edge WebView2 Runtime 和 Go 1.26。执行：

```powershell
.\build.ps1
```

EXE 内嵌界面和 Python 主程序；把 EXE 与本仓库的 `tools` 目录放在同一层。运行任务还需要 FFmpeg / ffprobe（在 PATH 中）和 Python 环境：

```powershell
py -3.11 -m venv .venv
.\.venv\Scripts\python.exe -m pip install -r requirements.txt
$env:SUBTITLE_STUDIO_PYTHON = (Resolve-Path .\.venv\Scripts\python.exe).Path
.\SubtitleStudio.exe
```

已经有 `%LOCALAPPDATA%\VoiceTransl-Codex\venv` 的机器默认沿用该 Python 环境。

| 模型 | 额外条件 |
| --- | --- |
| 本机 Qwen3-ASR | `%LOCALAPPDATA%\VoiceTransl-Codex\crispasr` 下有 CrispASR，`models` 下有对应 GGUF 和 FireRed VAD |
| 本机 Qwen2.5 3B | `%LOCALAPPDATA%\VoiceTransl-Codex\local-translation` 下有 `qwen2.5-3b-instruct-q4_k_m.gguf`，其 `runtime` 下有 `llama-server.exe` |
| Groq Whisper | 设置 `GROQ_API_KEY`；对应语音分段发给该服务 |
| OpenAI Whisper / GPT-4o mini | 设置 `OPENAI_API_KEY`；云端识别发送音频，云端翻译仅发送识别文本 |

模型、第三方运行时、密钥、下载缓存及任务数据不在此仓库内。云端模型按个人账户收费。环境变量变更后需重启应用。开发可用 `SUBTITLE_STUDIO_DATA` 指定独立数据目录。

运行 `go test ./...` 检查任务状态、取消、续跑和 API；设置 `SUBTITLE_STUDIO_INTEGRATION=1` 可额外用自生成音频验证本机模型链路。
