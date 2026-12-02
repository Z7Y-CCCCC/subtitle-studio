package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const ffmpegArchive = "https://github.com/GyanD/codexffmpeg/releases/download/9.1/ffmpeg-9.1-essentials_build.zip"
const ffmpegSHA256 = "b9bbbb3acece000cbeec994f856649354e52c773807841e78908374b24d658fd"
const ffmpegMax = 126 << 20

type runtimeManager struct {
	mu         sync.Mutex
	enabled    bool
	exeDir     string
	modelRoot  string
	ffbin      string
	ffOK       bool
	pythonOK   bool
	installing bool
	stage      string
	cancel     context.CancelFunc
	localASR   bool
	localTR    bool
}

type setupView struct {
	Python       bool             `json:"python"`
	FFmpeg       bool             `json:"ffmpeg"`
	Installing   bool             `json:"installing"`
	Stage        string           `json:"stage,omitempty"`
	LocalASR     bool             `json:"localASR"`
	LocalTR      bool             `json:"localTR"`
	Groq         bool             `json:"groq"`
	OpenAI       bool             `json:"openai"`
	GroqStored   bool             `json:"groqStored"`
	OpenAIStored bool             `json:"openaiStored"`
	Profiles     []serviceProfile `json:"profiles"`
}

func (s *Studio) discover(exe, base string) {
	r := &s.runtime
	r.enabled = true
	r.exeDir = exe
	r.modelRoot = filepath.Join(base, "VoiceTransl-Codex")
	if s.python == "" {
		for _, p := range []string{filepath.Join(exe, "runtime", "python", "python.exe"), filepath.Join(exe, ".venv", "Scripts", "python.exe"), filepath.Join(r.modelRoot, "venv", "Scripts", "python.exe")} {
			if hasOutput(filepath.Dir(p), filepath.Base(p)) {
				s.python = p
				break
			}
		}
	}
	s.refreshRuntime()
}

func findExe(root, name string) bool {
	found := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.EqualFold(d.Name(), name) && hasOutput(filepath.Dir(p), d.Name()) {
			return errFound
		}
		return nil
	})
	return found == errFound
}

var errFound = errors.New("found")

func (s *Studio) refreshRuntime() {
	r := &s.runtime
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pythonOK = s.python != "" && hasOutput(filepath.Dir(s.python), filepath.Base(s.python)) && hasOutput(s.tools, "url_to_srt.py")
	folders := []string{filepath.Join(r.exeDir, "runtime", "bin"), filepath.Join(s.root, "runtime", "ffmpeg-"+ffmpegSHA256[:12])}
	r.ffbin, r.ffOK = "", false
	for _, p := range folders {
		if hasOutput(p, "ffmpeg.exe") && hasOutput(p, "ffprobe.exe") {
			r.ffbin, r.ffOK = p, true
			break
		}
	}
	if !r.ffOK {
		f, e := exec.LookPath("ffmpeg.exe")
		p, e2 := exec.LookPath("ffprobe.exe")
		if e == nil && e2 == nil && filepath.IsAbs(f) && filepath.IsAbs(p) {
			r.ffOK = true
		}
	}
	r.localASR = r.modelRoot != "" && hasOutput(filepath.Join(r.modelRoot, "models"), "qwen3-asr-1.7b-q4_k.gguf") && findExe(filepath.Join(r.modelRoot, "crispasr"), "crispasr.exe")
	r.localTR = r.modelRoot != "" && hasOutput(filepath.Join(r.modelRoot, "local-translation"), "qwen2.5-3b-instruct-q4_k_m.gguf") && findExe(filepath.Join(r.modelRoot, "local-translation", "runtime"), "llama-server.exe")
}

func (s *Studio) setupSnapshot() setupView {
	r := &s.runtime
	r.mu.Lock()
	v := setupView{Python: r.pythonOK, FFmpeg: r.ffOK, LocalASR: r.localASR, LocalTR: r.localTR, Installing: r.installing, Stage: r.stage, Profiles: []serviceProfile{}}
	r.mu.Unlock()
	s.services.mu.Lock()
	defer s.services.mu.Unlock()
	if data, e := readVault(s.root); e == nil {
		g, _ := builtIn(data, "groq")
		o, _ := builtIn(data, "openai")
		v.Groq, v.OpenAI = g != "", o != ""
		v.GroqStored, v.OpenAIStored = data.Groq != "", data.OpenAI != ""
		for _, p := range data.Custom {
			v.Profiles = append(v.Profiles, p.serviceProfile)
		}
	}
	return v
}

func (s *Studio) runtimePath(c jobConfig) (string, error) {
	r := &s.runtime
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled {
		return "", nil
	}
	if !r.pythonOK {
		return "", errors.New("缺少运行环境，请解压并使用完整版。")
	}
	if !r.ffOK {
		return "", errors.New("请先在首页准备媒体工具。")
	}
	if c.ASR == "local" && !r.localASR {
		return "", errors.New("未检测到本机识别模型，请配置 Groq 或 OpenAI。")
	}
	if c.Translate == "bundled" && !r.localTR {
		return "", errors.New("未检测到本机翻译模型，请配置 Groq 或其他翻译服务。")
	}
	return r.ffbin, nil
}

func (s *Studio) prepareFFmpeg() error {
	r := &s.runtime
	r.mu.Lock()
	if r.ffOK || r.installing {
		r.mu.Unlock()
		return nil
	}
	if !r.pythonOK {
		r.mu.Unlock()
		return errors.New("请先获取并解压完整版。")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	r.cancel, r.installing, r.stage = cancel, true, "正在下载媒体工具（约 114 MB）…"
	r.mu.Unlock()
	go func() {
		defer cancel()
		dest := filepath.Join(s.root, "runtime", "ffmpeg-"+ffmpegSHA256[:12])
		err := downloadMedia(ctx, dest, func(msg string) { r.mu.Lock(); r.stage = msg; r.mu.Unlock() })
		r.mu.Lock()
		defer r.mu.Unlock()
		r.installing, r.cancel = false, nil
		if err != nil {
			r.stage = err.Error()
			return
		}
		r.ffbin, r.ffOK, r.stage = dest, true, ""
	}()
	return nil
}

func (s *Studio) cancelPreparation() {
	r := &s.runtime
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		r.cancel()
	}
}

func downloadMedia(ctx context.Context, dest string, stage func(string)) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return errors.New("无法创建媒体工具目录。")
	}
	temp, err := os.MkdirTemp(filepath.Dir(dest), ".prepare-")
	if err != nil {
		return errors.New("无法创建下载目录。")
	}
	defer os.RemoveAll(temp)

	// Only HTTPS redirects to GitHub's release infrastructure are accepted.
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		h := strings.ToLower(req.URL.Hostname())
		if len(via) > 5 || req.URL.Scheme != "https" || (h != "github.com" && !strings.HasSuffix(h, ".githubusercontent.com")) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, ffmpegArchive, nil)
	if err != nil {
		return errors.New("无法准备下载。")
	}
	resp, err := client.Do(request)
	if err != nil || resp.StatusCode != 200 {
		if resp != nil {
			resp.Body.Close()
		}
		return errors.New("未能下载媒体工具。请检查 GitHub 网络连接后重试。")
	}
	defer resp.Body.Close()
	if resp.ContentLength > ffmpegMax {
		return errors.New("媒体工具下载大小异常。")
	}
	archive := filepath.Join(temp, "ffmpeg.zip")
	f, err := os.Create(archive)
	if err != nil {
		return errors.New("没有足够的磁盘空间保存下载。")
	}
	hash := sha256.New()
	length, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(resp.Body, ffmpegMax+1))
	closeErr := f.Close()
	if err != nil || closeErr != nil || length > ffmpegMax || ctx.Err() != nil {
		return errors.New("下载未完成。请重试。")
	}
	if hex.EncodeToString(hash.Sum(nil)) != ffmpegSHA256 {
		return errors.New("下载校验失败，文件未安装。")
	}
	stage("校验通过，正在解压媒体工具…")
	dir := filepath.Join(temp, "bin")
	if os.Mkdir(dir, 0700) != nil || unpackMedia(archive, dir) != nil {
		return errors.New("无法解压媒体工具。")
	}
	if ctx.Err() != nil {
		return errors.New("媒体工具准备已取消。")
	}
	if err := os.Rename(dir, dest); err != nil {
		if !hasOutput(dest, "ffmpeg.exe") || !hasOutput(dest, "ffprobe.exe") {
			return errors.New("无法启用媒体工具。")
		}
	}
	return nil
}

func unpackMedia(src, dest string) error {
	z, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer z.Close()
	seen := map[string]bool{}
	for _, f := range z.File {
		name := path.Base(f.Name)
		if (name != "ffmpeg.exe" && name != "ffprobe.exe") || !strings.HasSuffix(path.Dir(f.Name), "/bin") {
			continue
		}
		if seen[name] || !f.Mode().IsRegular() || f.UncompressedSize64 == 0 || f.UncompressedSize64 > 160<<20 {
			return errors.New("invalid media-tool archive")
		}
		seen[name] = true
		in, e := f.Open()
		if e != nil {
			return e
		}
		out, e := os.OpenFile(filepath.Join(dest, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if e != nil {
			in.Close()
			return e
		}
		n, e := io.Copy(out, io.LimitReader(in, 160<<20))
		cerr := out.Close()
		in.Close()
		if e != nil || cerr != nil || uint64(n) != f.UncompressedSize64 {
			return errors.New("incomplete extracted media tool")
		}
	}
	if len(seen) != 2 {
		return errors.New("missing media tools")
	}
	return nil
}
