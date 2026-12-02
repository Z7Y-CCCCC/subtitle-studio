# 字幕工坊 · Windows

将可读取的日语点播音轨生成简体中文字幕。适用于 Windows 10/11 x64。

## 首次使用

1. 从 [Releases](https://github.com/Z7Y-CCCCC/subtitle-studio/releases) 下载 **SubtitleStudio-Windows-x64.zip**，完整解压，双击 `SubtitleStudio.exe`。完整版内带 Python，不必自行安装或配环境变量。
2. 首页提示缺本机模型时，点 **连接 Groq**。登录 [Groq Console](https://console.groq.com/keys)，创建自己的 Key，粘贴回软件并点 **测试并启用**。一个 Key 同时开通 **Whisper Large v3** 识别和 **GPT-OSS 20B** 翻译。测试只发送内置静音和短句，不发送任务素材。免费套餐有[用量限制](https://console.groq.com/docs/rate-limits)。
3. 若提示 **准备媒体工具**，点一下即可。软件会下载约 114 MB 的 FFmpeg，校验 SHA-256 后装到本机应用数据目录，无需管理员权限。电脑已有 FFmpeg 和 ffprobe（可从 PATH 找到）时会跳过此步。GitHub 下载失败时，可自行按 [FFmpeg 官方下载指引](https://ffmpeg.org/download.html#build-windows)安装后点 **重新检测**。
4. 粘贴来源允许程序读取的链接，点 **生成字幕**。完成后点 **打开输出目录**，可取 `subtitle.srt`、`subtitle.vtt`、`japanese.srt` 和 `audio.flac`。

若系统缺少 WebView2，请安装微软的 [Evergreen Runtime](https://developer.microsoft.com/microsoft-edge/webview2/)。

## 模型和任务

- **管理模型**可启用 Groq、OpenAI，或添加支持 JSON 模式的 OpenAI 兼容翻译接口（如 Ollama、LM Studio）。填写名称、API 地址和模型 ID，测试通过后即可在翻译下拉框选择。支持 HTTPS；纯 HTTP 仅允许本机回环地址。密钥由 Windows DPAPI 加密后保存在当前用户的应用数据目录，不放入日志或任务文件。
- 云端识别发送音频，云端翻译只发送识别文本；不会静默改用其他服务或付费模型。遇到限流可等待，或选择另一模型后点 **继续上次任务**。已保存的分段不会重译。
- 本机模型不是便携包的一部分。已有本机 CrispASR / Qwen3 和 llama.cpp / Qwen2.5 的用户可继续选择本机：默认检查 `%LOCALAPPDATA%\VoiceTransl-Codex` 下的 `crispasr`、`models`、`local-translation`。应用仍兼容启动进程提供的 `GROQ_API_KEY`、`OPENAI_API_KEY`。
- 任务默认保存在 `%LOCALAPPDATA%\SubtitleStudio\jobs`。允许读取的 MP4、M3U8、音频直链及部分播放页可用；不绕过登录、Cloudflare 验证或 DRM。没有播放器覆盖和手机局域网分享。

## 开发构建

需要 Windows x64、Edge WebView2 Runtime 和 Go 1.26。运行 `.\build.ps1` 构建 EXE。源码运行时可用下列命令创建 Python 环境：

```powershell
py -3.13 -m venv .venv
.\.venv\Scripts\python.exe -m pip install -r requirements.txt
.\SubtitleStudio.exe
```

也可用 `SUBTITLE_STUDIO_PYTHON` 指定已安装的环境，或用 `SUBTITLE_STUDIO_DATA` 指定隔离数据目录。

在装有 Python 3.13（包括 pip）的 Windows x64 上运行 `.\build-portable.ps1` 生成 ZIP。打包脚本通过 SHA-256 校验 [Python 官方嵌入发行版](https://www.python.org/downloads/release/python-31317/)，并附带 Python 和 Python 包的分发许可文件。媒体工具不重新分发，首次使用时从 [发布方](https://github.com/GyanD/codexffmpeg/releases/tag/9.1) 下载。

`go test ./...` 验证首次启动、密钥加密保存、自定义服务、任务断点和 API。用 `SUBTITLE_STUDIO_INTEGRATION=1` 可额外跑自生成音频测试；追加 `SUBTITLE_STUDIO_INTEGRATION_PROVIDER=groq` 会用配置好的 Groq Key 调用测试，可能计入额度。
