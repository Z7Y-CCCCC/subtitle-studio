package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type jobRequest struct {
	Source    string `json:"source,omitempty"`
	ASR       string `json:"asr"`
	Translate string `json:"translate"`
	ResumeID  string `json:"resumeId,omitempty"`
}

type jobConfig struct {
	Source    string `json:"source"`
	ASR       string `json:"asr"`
	Translate string `json:"translate"`
	Mode      string `json:"mode"`
	Timing    string `json:"timing"`
	Theme     string `json:"theme"`
	Resume    bool   `json:"resume,omitempty"`
	ASRToken  string `json:"asrToken,omitempty"`
	TRToken   string `json:"trToken,omitempty"`
	TRURL     string `json:"trURL,omitempty"`
	TRModel   string `json:"trModel,omitempty"`
}

func newJobConfig(r jobRequest) (jobConfig, error) {
	r.Source = strings.TrimSpace(r.Source)
	c := jobConfig{Source: r.Source, ASR: r.ASR, Translate: r.Translate, Mode: "quality", Timing: "segments", Theme: "general"}
	if r.ResumeID != "" {
		if !validJobID(r.ResumeID) || c.Source != "" {
			return c, errors.New("上次任务标识无效。")
		}
	} else {
		u, e := url.Parse(c.Source)
		if e != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || len(c.Source) > 8192 || strings.ContainsAny(c.Source, "\r\n\x00") {
			return c, errors.New("请粘贴完整的 HTTP 或 HTTPS 播放链接。")
		}
	}
	if c.ASR != "local" && c.ASR != "groq" && c.ASR != "openai" {
		return c, errors.New("请选择列表中的识别模型。")
	}
	if c.Translate != "bundled" && c.Translate != "openai" && c.Translate != "groq" &&
		(!strings.HasPrefix(c.Translate, "custom-") || !validJobID(strings.TrimPrefix(c.Translate, "custom-"))) {
		return c, errors.New("请选择列表中的翻译模型。")
	}
	return c, nil
}

func workStep(stage string) int {
	switch stage {
	case "resolve":
		return 1
	case "download", "extract":
		return 2
	case "asr", "timing":
		return 3
	case "translate", "partial":
		return 4
	case "audio", "export", "done":
		return 5
	}
	return 0
}

func (s *Studio) resumableLocked() *ResumeInfo {
	j := s.status
	if j.ID == "" || j.Active || j.Stage == "done" || j.Preview || j.AudioOnly {
		return nil
	}
	return &ResumeInfo{ID: j.ID, Source: j.Source, ASR: j.ASR, Translate: j.Translate, DoneChunks: j.Committed, TotalChunks: j.ChunkTotal, Cues: j.Cues, Total: j.Total, HasAudio: j.Audio}
}

func (s *Studio) saveStatusLocked() {
	if !s.jobSaved || s.status.ID == "" {
		return
	}
	s.status.UpdatedAt = time.Now()
	b, err := json.Marshal(s.status)
	if err != nil {
		return
	}
	f, err := os.CreateTemp(s.root, ".last-job-*.tmp")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	closeErr := f.Close()
	if err == nil && closeErr == nil {
		_ = os.Rename(f.Name(), filepath.Join(s.root, "last-job.json"))
	}
}

func (s *Studio) restore() {
	b, err := os.ReadFile(filepath.Join(s.root, "last-job.json"))
	var j Status
	if err == nil && json.Unmarshal(b, &j) == nil && validJobID(j.ID) {
		dir := filepath.Join(s.root, "jobs", j.ID)
		if f, e := os.Stat(dir); e == nil && f.IsDir() {
			s.status, s.dir, s.jobSaved = j, dir, true
			s.reconcile()
			return
		}
	}
	root := filepath.Join(s.root, "jobs")
	entries, _ := os.ReadDir(root)
	type candidate struct {
		id      string
		touched time.Time
	}
	candidates := make([]candidate, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || !validJobID(e.Name()) {
			continue
		}
		o, err := e.Info()
		if err != nil {
			continue
		}
		at := o.ModTime()
		for _, name := range []string{"checkpoint.json", "chunks.csv", "subtitle.srt"} {
			if f, err := os.Stat(filepath.Join(root, e.Name(), name)); err == nil && f.ModTime().After(at) {
				at = f.ModTime()
			}
		}
		candidates = append(candidates, candidate{e.Name(), at})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].touched.After(candidates[j].touched) })
	var best *ResumeInfo
	var latest time.Time
	for _, c := range candidates {
		if best, latest = inspectResumeDir(filepath.Join(root, c.id), c.id); best != nil {
			break
		}
	}
	if best == nil {
		return
	}
	s.dir = filepath.Join(root, best.ID)
	s.status = Status{ID: best.ID, Source: best.Source, ASR: best.ASR, Translate: best.Translate, UpdatedAt: latest,
		Stage: "cancelled", Message: "上次任务未完成，可以继续。"}
	s.jobSaved = true
	s.reconcile()
}

func (s *Studio) reconcile() {
	j := &s.status
	if j.Active || j.Stage == "stopping" {
		j.Active = false
		j.Stage = "cancelled"
		j.Message = "上次任务已中断，可以继续。"
	}
	if info, _ := inspectResumeDir(s.dir, j.ID); info != nil {
		if j.Source == "" {
			j.Source = info.Source
		}
		j.Committed, j.ChunkTotal, j.Cues, j.Total = info.DoneChunks, info.TotalChunks, info.Cues, info.Total
		j.ChunkIndex = info.DoneChunks
		if info.Done && hasOutput(s.dir, "subtitle.srt") {
			j.Stage, j.Message, j.Step, j.Percent = "done", "字幕已生成。", 5, 100
		} else if info.Done && j.Stage == "done" {
			j.Stage, j.Message = "error", "找不到上次生成的字幕文件。"
		} else if j.Step < 4 && info.DoneChunks > 0 {
			j.Step = 4
		}
	} else if j.Stage != "done" {
		j.Committed, j.Cues = 0, 0
	} else if !hasOutput(s.dir, "subtitle.srt") {
		j.Stage, j.Message = "error", "找不到上次生成的字幕文件。"
	}
	j.Subtitle = hasOutput(s.dir, "subtitle.srt")
	j.Audio = hasOutput(s.dir, "audio.flac")
}

func hasOutput(dir, name string) bool {
	f, e := os.Stat(filepath.Join(dir, name))
	return e == nil && !f.IsDir() && f.Size() > 0
}
