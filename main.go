package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed web/index.html web/app.css web/app.js web/setup.js web/mark.svg worker.py
var bundled embed.FS

type Status struct {
	Source     string    `json:"source,omitempty"`
	ASR        string    `json:"asr,omitempty"`
	Translate  string    `json:"translate,omitempty"`
	Step       int       `json:"step,omitempty"`
	Committed  int       `json:"committed,omitempty"`
	StartedAt  time.Time `json:"startedAt,omitzero"`
	UpdatedAt  time.Time `json:"updatedAt,omitzero"`
	ID         string    `json:"id"`
	Stage      string    `json:"stage"`
	Message    string    `json:"message"`
	Active     bool      `json:"active"`
	Audio      bool      `json:"audio"`
	Subtitle   bool      `json:"subtitle"`
	Blocked    bool      `json:"blocked"`
	Preview    bool      `json:"preview"`
	AudioOnly  bool      `json:"audioOnly"`
	Cues       int       `json:"cues"`
	ReviewCues int       `json:"reviewCues,omitempty"`
	Seconds    float64   `json:"seconds"`
	Total      float64   `json:"total"`
	Route      string    `json:"route,omitempty"`
	Speed      string    `json:"speed,omitempty"`
	SegDone    int       `json:"segDone,omitempty"`
	SegTotal   int       `json:"segTotal,omitempty"`
	ChunkIndex int       `json:"chunkIndex,omitempty"`
	ChunkTotal int       `json:"chunkTotal,omitempty"`
	Detail     string    `json:"detail,omitempty"`
	Percent    float64   `json:"percent,omitempty"`
}

type ResumeInfo struct {
	ASR         string  `json:"asr,omitempty"`
	ID          string  `json:"id"`
	Source      string  `json:"source,omitempty"`
	Mode        string  `json:"mode,omitempty"`
	Theme       string  `json:"theme,omitempty"`
	Translate   string  `json:"translate,omitempty"`
	Terms       string  `json:"terms,omitempty"`
	DoneChunks  int     `json:"doneChunks"`
	TotalChunks int     `json:"totalChunks"`
	Cues        int     `json:"cues"`
	Seconds     float64 `json:"seconds"`
	Total       float64 `json:"total"`
	HasAudio    bool    `json:"hasAudio"`
	Done        bool    `json:"done"`
}

func validJobID(id string) bool {
	if len(id) != 12 {
		return false
	}
	for _, c := range id {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func parseSRTStamp(s string) (float64, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", "."))
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0, false
	}
	h, e1 := strconv.Atoi(parts[0])
	m, e2 := strconv.Atoi(parts[1])
	sec, e3 := strconv.ParseFloat(parts[2], 64)
	if e1 != nil || e2 != nil || e3 != nil || h < 0 || m < 0 || m >= 60 || sec < 0 || sec >= 60 || math.IsNaN(sec) {
		return 0, false
	}
	return float64(h*3600+m*60) + sec, true
}

func inspectResumeDir(dir, id string) (*ResumeInfo, time.Time) {
	if dir == "" || !validJobID(id) {
		return nil, time.Time{}
	}
	stDir, err := os.Stat(dir)
	if err != nil || !stDir.IsDir() {
		return nil, time.Time{}
	}
	modTime := stDir.ModTime()
	bumpMod := func(p string) {
		if fi, e := os.Stat(p); e == nil && fi.ModTime().After(modTime) {
			modTime = fi.ModTime()
		}
	}
	hasAudio := false
	for _, name := range []string{"audio.flac", "audio-00000.flac"} {
		if fi, e := os.Stat(filepath.Join(dir, name)); e == nil && !fi.IsDir() && fi.Size() > 100 {
			hasAudio = true
			if fi.ModTime().After(modTime) {
				modTime = fi.ModTime()
			}
		}
	}
	cpPath := filepath.Join(dir, "checkpoint.json")
	if b, e := os.ReadFile(cpPath); e == nil {
		bumpMod(cpPath)
		var cp struct {
			ASR         string  `json:"asr"`
			Source      string  `json:"source"`
			Mode        string  `json:"mode"`
			Theme       string  `json:"theme"`
			Translate   string  `json:"translate"`
			Terms       string  `json:"terms"`
			Preview     bool    `json:"preview"`
			AudioOnly   bool    `json:"audioOnly"`
			Target      float64 `json:"target"`
			TotalChunks int     `json:"total_chunks"`
			ChunksDone  int     `json:"chunks_done"`
			Cues        int     `json:"cues"`
			Seconds     float64 `json:"seconds"`
			Done        bool    `json:"done"`
		}
		if json.Unmarshal(b, &cp) == nil {
			if cp.Preview || cp.AudioOnly {
				return nil, time.Time{}
			}
			if !hasAudio && cp.TotalChunks == 0 && cp.Cues == 0 {
				return nil, time.Time{}
			}
			return &ResumeInfo{
				ID:          id,
				Source:      cp.Source,
				ASR:         cp.ASR,
				Mode:        cp.Mode,
				Theme:       cp.Theme,
				Translate:   cp.Translate,
				Terms:       cp.Terms,
				DoneChunks:  cp.ChunksDone,
				TotalChunks: cp.TotalChunks,
				Cues:        cp.Cues,
				Seconds:     cp.Seconds,
				Total:       cp.Target,
				HasAudio:    hasAudio,
				Done:        cp.Done,
			}, modTime
		}
	}
	// Fallback recovery for legacy incomplete job folders (e.g. pre-checkpoint tasks with chunks.csv + subtitle.srt).
	csvPath := filepath.Join(dir, "chunks.csv")
	bumpMod(csvPath)
	var starts []float64
	var totalSec float64
	if b, e := os.ReadFile(csvPath); e == nil {
		for _, ln := range strings.Split(string(b), "\n") {
			ln = strings.TrimSpace(ln)
			if ln == "" {
				continue
			}
			cols := strings.Split(ln, ",")
			if len(cols) != 3 || !strings.HasPrefix(cols[0], "audio-") || !strings.HasSuffix(cols[0], ".flac") {
				continue
			}
			if fi, e2 := os.Stat(filepath.Join(dir, cols[0])); e2 != nil || fi.Size() <= 100 {
				break
			}
			st, e1 := strconv.ParseFloat(cols[1], 64)
			en, e2 := strconv.ParseFloat(cols[2], 64)
			if e1 == nil && e2 == nil && st >= 0 && en > st && !math.IsInf(en, 0) {
				starts = append(starts, st)
				totalSec = en
			}
		}
	}
	srtPath := filepath.Join(dir, "subtitle.srt")
	bumpMod(srtPath)
	cues := 0
	lastSubEnd := 0.0
	if b, e := os.ReadFile(srtPath); e == nil {
		for _, ln := range strings.Split(string(b), "\n") {
			if strings.Contains(ln, "-->") {
				parts := strings.SplitN(ln, "-->", 2)
				if endSec, ok := parseSRTStamp(parts[1]); ok {
					cues++
					lastSubEnd = endSec
				}
			}
		}
	}
	if len(starts) == 0 && !hasAudio && cues == 0 {
		return nil, time.Time{}
	}
	doneChunks := 0
	for _, st := range starts {
		if st < lastSubEnd-0.5 {
			doneChunks++
		}
	}
	_, hasFullFlac := os.Stat(filepath.Join(dir, "audio.flac"))
	done := hasFullFlac == nil && len(starts) > 0 && doneChunks >= len(starts)
	return &ResumeInfo{
		ID:          id,
		DoneChunks:  doneChunks,
		TotalChunks: len(starts),
		Cues:        cues,
		Seconds:     lastSubEnd,
		Total:       totalSec,
		HasAudio:    hasAudio,
		Done:        done,
	}, modTime
}

type statusView struct {
	Job    Status      `json:"job"`
	Resume *ResumeInfo `json:"resume"`
}

// The workspace is restored once at startup; polling only reads memory.
func (s *Studio) snapshot() statusView {
	s.Lock()
	defer s.Unlock()
	return statusView{Job: s.status, Resume: s.resumableLocked()}
}

type Studio struct {
	sync.Mutex
	status                   Status
	root, tools, python, dir string
	cmd                      *exec.Cmd
	stopDone                 chan struct{}
	jobSaved                 bool
	services                 servicesState
	runtime                  runtimeManager
}

func token() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func toolPath() string {
	if path := os.Getenv("SUBTITLE_STUDIO_TOOLS"); path != "" {
		return path
	}
	exe, _ := os.Executable()
	cwd, _ := os.Getwd()
	for _, base := range []string{filepath.Dir(exe), cwd} {
		for range 5 {
			p := filepath.Join(base, "tools")
			if _, e := os.Stat(filepath.Join(p, "url_to_srt.py")); e == nil {
				return p
			}
			base = filepath.Dir(base)
		}
	}
	return ""
}

func hidden(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func (s *Studio) start(req jobRequest) error {
	cfg, err := newJobConfig(req)
	if err != nil {
		return err
	}
	s.Lock()
	defer s.Unlock()
	if s.cmd != nil || s.stopDone != nil || s.status.Active {
		return errors.New("已有任务正在运行。")
	}
	if err := s.fillService(&cfg); err != nil {
		return err
	}
	bin, err := s.runtimePath(cfg)
	if err != nil {
		return err
	}
	if s.tools == "" {
		return errors.New("找不到现有工作区的 tools 目录。请保留 EXE 在项目内，或设置 SUBTITLE_STUDIO_TOOLS。")
	}
	if _, err := os.Stat(s.python); err != nil {
		return errors.New("找不到现有 VoiceTransl Python 环境。")
	}
	id := token()[:12]
	dir := filepath.Join(s.root, "jobs", id)
	var resumeInfo *ResumeInfo
	if req.ResumeID != "" {
		id = req.ResumeID
		dir = filepath.Join(s.root, "jobs", id)
		st, err := os.Stat(dir)
		if err != nil || !st.IsDir() {
			return errors.New("找不到上次任务。")
		}
		if s.status.ID != "" && id != s.status.ID {
			return errors.New("只能继续当前工作台上的任务。")
		}
		resumeInfo, _ = inspectResumeDir(dir, id)
		if (resumeInfo != nil && resumeInfo.Done) || (s.status.ID == id && s.status.Stage == "done") {
			return errors.New("这条任务已完成。")
		}
		cfg.Resume = true
		cfg.Source = s.status.Source
		if resumeInfo != nil && cfg.Source == "" {
			cfg.Source = resumeInfo.Source
		}
		if cfg.Source == "" {
			cfg.Source = "__resume__"
		}
	} else if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	worker, _ := bundled.ReadFile("worker.py")
	workerPath := filepath.Join(s.root, "worker.py")
	if err := os.WriteFile(workerPath, worker, 0600); err != nil {
		return err
	}
	cmd := exec.Command(s.python, "-X", "utf8", workerPath, dir)
	hidden(cmd)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(name, "GROQ_API_KEY") && !strings.EqualFold(name, "OPENAI_API_KEY") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "PYTHONIOENCODING=utf-8", "SUBTITLE_STUDIO_TOOLS="+s.tools)
	if bin != "" {
		cmd.Env = append(cmd.Env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	s.cmd = cmd
	s.dir = dir
	s.jobSaved = true
	now := time.Now()
	if req.ResumeID != "" && !s.status.StartedAt.IsZero() {
		now = s.status.StartedAt
	}
	initStatus := Status{ID: id, Source: cfg.Source, ASR: cfg.ASR, Translate: cfg.Translate, Stage: "resolve",
		Step: 1, Message: "正在解析链接…", Active: true, StartedAt: now}
	if resumeInfo != nil {
		initStatus.Message = "正在从断点恢复任务并加载新模型设定…"
		initStatus.Cues = resumeInfo.Cues
		initStatus.Seconds = resumeInfo.Seconds
		initStatus.Total = resumeInfo.Total
		initStatus.ChunkIndex = resumeInfo.DoneChunks
		initStatus.Committed = resumeInfo.DoneChunks
		initStatus.ChunkTotal = resumeInfo.TotalChunks
		if resumeInfo.Total > 0 && resumeInfo.Seconds > 0 {
			initStatus.Percent = resumeInfo.Seconds / resumeInfo.Total * 100
		}
	}
	s.status = initStatus
	s.saveStatusLocked()
	go func() {
		scan := bufio.NewScanner(out)
		scan.Buffer(make([]byte, 4096), 256*1024)
		for scan.Scan() {
			var e Status
			if json.Unmarshal(scan.Bytes(), &e) != nil || e.Stage == "" {
				continue
			}
			s.Lock()
			if s.cmd == cmd && s.status.Stage != "stopping" {
				if e.Stage == "dl_progress" || e.Stage == "bg_progress" {
					if e.Route != "" {
						s.status.Route = e.Route
					}
					if e.Speed != "" {
						s.status.Speed = e.Speed
					}
					if e.SegTotal > 0 {
						s.status.SegDone = e.SegDone
						s.status.SegTotal = e.SegTotal
					}
					if e.Detail != "" {
						s.status.Detail = e.Detail
					}
					if e.Stage == "dl_progress" && (s.status.Stage == "resolve" || s.status.Stage == "download") {
						s.status.Stage = "download"
						s.status.Step = 2
						if e.Message != "" {
							s.status.Message = e.Message
						}
						if e.Percent > 0 {
							s.status.Percent = e.Percent
						}
					}
					s.Unlock()
					continue
				}
				prevStep := s.status.Step
				s.status.Stage = e.Stage
				if step := workStep(e.Stage); step > s.status.Step {
					s.status.Step = step
				}
				if e.Stage == "partial" && e.ChunkIndex > s.status.Committed {
					s.status.Committed = e.ChunkIndex
				}
				s.status.Message = e.Message
				s.status.Blocked = e.Blocked
				s.status.Audio = s.status.Audio || e.Audio
				s.status.Subtitle = s.status.Subtitle || e.Subtitle
				if e.Cues > 0 {
					s.status.Cues = e.Cues
				}
				if e.ReviewCues > 0 {
					s.status.ReviewCues = e.ReviewCues
				}
				if e.Seconds > 0 {
					s.status.Seconds = e.Seconds
				}
				if e.Total > 0 {
					s.status.Total = e.Total
				}
				if e.Route != "" {
					s.status.Route = e.Route
				}
				if e.Speed != "" {
					s.status.Speed = e.Speed
				}
				if e.SegTotal > 0 {
					s.status.SegDone = e.SegDone
					s.status.SegTotal = e.SegTotal
				}
				if e.ChunkTotal > 0 {
					s.status.ChunkIndex = e.ChunkIndex
					s.status.ChunkTotal = e.ChunkTotal
				}
				if e.Detail != "" {
					s.status.Detail = e.Detail
				}
				if e.Percent > 0 {
					s.status.Percent = e.Percent
				}
				if e.Stage == "done" {
					s.status.Percent = 100
				}
				if s.status.Step != prevStep || e.Stage == "partial" {
					s.saveStatusLocked()
				}
			}
			s.Unlock()
		}
		// Close a broken event pipe instead of waiting while the child blocks writing to it.
		if scan.Err() != nil {
			_ = out.Close()
		}
		err := cmd.Wait()
		s.Lock()
		defer s.Unlock()
		if s.cmd != cmd {
			return
		}
		s.cmd = nil
		for file, flag := range map[string]*bool{"audio.flac": &s.status.Audio, "subtitle.srt": &s.status.Subtitle} {
			if fi, e := os.Stat(filepath.Join(dir, file)); e == nil && !fi.IsDir() && fi.Size() > 0 {
				*flag = true
			}
		}
		if s.status.Stage == "stopping" {
			s.finishStopLocked()
			return
		}
		s.status.Active = false
		if s.status.Stage != "error" && (err != nil || scan.Err() != nil || s.status.Stage != "done") {
			s.status.Stage = "error"
			s.status.Message = "任务进程异常退出。"
		}
		s.saveStatusLocked()
	}()
	return nil
}

func killTree(p *exec.Cmd) {
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "taskkill.exe", "/PID", strconv.Itoa(p.Process.Pid), "/T", "/F")
	hidden(cmd)
	if cmd.Run() != nil {
		_ = p.Process.Kill()
	}
}

func (s *Studio) finishStopLocked() {
	if s.status.Stage == "stopping" && s.cmd == nil && s.stopDone == nil {
		s.status.Stage = "cancelled"
		s.status.Active = false
		s.status.Message = "已停止，已保存的进度会保留。"
		s.saveStatusLocked()
	}
}

func (s *Studio) cancel() {
	s.Lock()
	if done := s.stopDone; done != nil {
		s.Unlock()
		<-done
		return
	}
	worker := s.cmd
	if worker == nil || s.status.Stage == "stopping" {
		s.Unlock()
		return
	}
	done := make(chan struct{})
	s.stopDone = done
	s.status.Stage, s.status.Active, s.status.Message = "stopping", true, "正在停止任务，已生成文件会保留。"
	s.Unlock()
	killTree(worker)
	s.Lock()
	s.stopDone = nil
	s.finishStopLocked()
	close(done)
	s.Unlock()
}

func send(w http.ResponseWriter, value any) {
	_ = json.NewEncoder(w).Encode(value)
}
func (s *Studio) api(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if r.Header.Get("X-Subtitle-Client") != "1" {
			w.WriteHeader(403)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, e := url.Parse(origin)
			if e != nil || !strings.EqualFold(u.Host, r.Host) {
				w.WriteHeader(403)
				return
			}
		}
		fail := func(e error) { w.WriteHeader(400); send(w, map[string]string{"error": e.Error()}) }
		read := func(dest any) bool {
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12000))
			d.DisallowUnknownFields()
			return d.Decode(dest) == nil
		}
		if r.Method == "GET" && r.URL.Path == "/api/setup" {
			send(w, s.setupSnapshot())
			return
		}
		if r.Method == "GET" && r.URL.Path == "/api/status" {
			send(w, s.snapshot())
			return
		}
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		switch r.URL.Path {
		case "/api/prepare-media":
			if e := s.prepareFFmpeg(); e != nil {
				fail(e)
				return
			}
		case "/api/setup-recheck":
			s.refreshRuntime()
		case "/api/setup-help":
			var req struct{ Which string }
			if !read(&req) {
				fail(errors.New("请求格式有误。"))
				return
			}
			link := map[string]string{
				"groq":     "https://console.groq.com/keys",
				"openai":   "https://platform.openai.com/api-keys",
				"download": "https://github.com/Z7Y-CCCCC/subtitle-studio/releases/latest",
			}[req.Which]
			if link == "" || exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", link).Start() != nil {
				fail(errors.New("未能打开浏览器。"))
				return
			}
		case "/api/setup-save":
			var req serviceInput
			if !read(&req) {
				fail(errors.New("配置格式有误。"))
				return
			}
			id, e := s.saveService(r.Context(), req)
			if e != nil {
				fail(e)
				return
			}
			send(w, map[string]string{"id": id})
			return
		case "/api/setup-remove":
			var req struct{ ID string }
			if !read(&req) {
				fail(errors.New("配置格式有误。"))
				return
			}
			if e := s.removeService(req.ID); e != nil {
				fail(e)
				return
			}
		case "/api/start":
			var req jobRequest
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12000))
			d.DisallowUnknownFields()
			if d.Decode(&req) != nil {
				fail(errors.New("请求格式有误。"))
				return
			}
			if e := s.start(req); e != nil {
				fail(e)
				return
			}
		case "/api/cancel":
			s.cancel()
		case "/api/folder":
			res := s.snapshot().Resume
			s.Lock()
			dir := s.dir
			if dir == "" && res != nil {
				dir = filepath.Join(s.root, "jobs", res.ID)
			}
			s.Unlock()
			if dir == "" {
				fail(errors.New("没有任务文件夹。"))
				return
			}
			if e := exec.Command("explorer.exe", dir).Start(); e != nil {
				fail(e)
				return
			}
		default:
			http.NotFound(w, r)
			return
		}
		send(w, map[string]bool{"ok": true})
	})
}

func main() {
	base := os.Getenv("LOCALAPPDATA")
	studio := &Studio{root: filepath.Join(base, "SubtitleStudio"), tools: toolPath()}
	if p := os.Getenv("SUBTITLE_STUDIO_DATA"); filepath.IsAbs(p) {
		studio.root = filepath.Clean(p)
	}
	if p := os.Getenv("SUBTITLE_STUDIO_PYTHON"); p != "" {
		studio.python = p
	}
	exe, _ := os.Executable()
	studio.discover(filepath.Dir(exe), base)
	studio.restore()
	assets, _ := fs.Sub(bundled, "web")
	app := application.New(application.Options{Name: "字幕工坊", Description: "音轨与字幕工作台",
		Assets:     application.AssetOptions{Handler: application.AssetFileServerFS(assets), Middleware: studio.api},
		OnShutdown: func() { studio.cancelPreparation(); studio.cancel() },
	})
	app.Window.NewWithOptions(application.WebviewWindowOptions{Title: "字幕工坊", Width: 1140, Height: 760, MinWidth: 610, MinHeight: 600, URL: "/", BackgroundColour: application.NewRGB(244, 243, 239)})
	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}
