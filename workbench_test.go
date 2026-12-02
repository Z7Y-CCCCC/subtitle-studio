package main

import (
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkbenchRestartAndResume(t *testing.T) {
	s := fixtureStudio(t)
	if e := s.start(jobRequest{Source: "http://fixture.invalid/wait", ASR: "local", Translate: "bundled"}); e != nil {
		t.Fatal(e)
	}
	previous := waitForState(t, s, func(j Status) bool { return j.Stage == "asr" })
	s.cancel()
	waitForState(t, s, func(j Status) bool { return !j.Active })
	next := &Studio{root: s.root, python: s.python, tools: s.tools}
	t.Cleanup(next.cancel)
	next.restore()
	got := next.snapshot()
	if got.Resume == nil || got.Job.ID != previous.ID || got.Job.Stage != "cancelled" || got.Job.Source != previous.Source || got.Job.Step != 3 {
		t.Fatalf("not recovered: %+v", got)
	}
	if e := next.start(jobRequest{Source: "http://other.invalid/media", ResumeID: got.Job.ID, ASR: "local", Translate: "bundled"}); e == nil {
		t.Fatal("resume allowed a different source")
	}
	if e := next.start(jobRequest{ResumeID: got.Job.ID, ASR: "local", Translate: "bundled"}); e != nil {
		t.Fatal(e)
	}
	resumed := waitForState(t, next, func(j Status) bool { return j.Stage == "asr" })
	if resumed.ID != previous.ID || !resumed.StartedAt.Equal(previous.StartedAt) {
		t.Fatalf("not the same task: %+v", resumed)
	}
}

func TestWorkbenchKeepsCompletedTask(t *testing.T) {
	root := t.TempDir()
	id := "0123456789ab"
	dir := filepath.Join(root, "jobs", id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"checkpoint.json": `{"done":true,"cues":1,"chunks_done":1,"total_chunks":1}`, "subtitle.srt": "test"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := &Studio{root: root, jobSaved: true, status: Status{ID: id, Stage: "export", Active: true}}
	old.saveStatusLocked()
	s := &Studio{root: root}
	s.restore()
	got := s.snapshot()
	if got.Job.Stage != "done" || !got.Job.Subtitle || got.Resume != nil || got.Job.Active {
		t.Fatalf("not reconciled: %+v", got)
	}
}

func TestWorkbenchRetiredRoutes(t *testing.T) {
	s := &Studio{root: t.TempDir()}
	for _, path := range []string{"/api/share", "/api/share/stop", "/api/capture", "/api/pick-file", "/latest/info", "/share.html"} {
		files, _ := fs.Sub(bundled, "web")
		r := httptest.NewRequest(http.MethodPost, "http://app.local"+path, strings.NewReader("{}"))
		r.Header.Set("X-Subtitle-Client", "1")
		w := httptest.NewRecorder()
		s.api(http.FileServer(http.FS(files))).ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d", path, w.Code)
		}
	}
}

func TestWorkbenchLocalMedia(t *testing.T) {
	if os.Getenv("SUBTITLE_STUDIO_INTEGRATION") != "1" {
		t.Skip("opt-in test for bundled local models")
	}
	root := t.TempDir()
	input := filepath.Join(root, "clip.wav")
	ff := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-nostdin", "-f", "lavfi", "-i", "flite=text='Tokyo. Osaka. Yokohama. Nagasaki.':voice=kal", "-af", "apad=pad_dur=2", "-y", input)
	if out, e := ff.CombinedOutput(); e != nil {
		t.Fatalf("synthetic audio: %v %s", e, out)
	}
	file := httptest.NewServer(http.FileServer(http.Dir(root)))
	defer file.Close()
	py := os.Getenv("SUBTITLE_STUDIO_PYTHON")
	if py == "" {
		py = filepath.Join(os.Getenv("LOCALAPPDATA"), "VoiceTransl-Codex", "venv", "Scripts", "python.exe")
	}
	s := &Studio{root: filepath.Join(root, "data"), python: py, tools: toolPath()}
	t.Cleanup(s.cancel)
	req := jobRequest{Source: file.URL + "/clip.wav", ASR: "local", Translate: "bundled"}
	if os.Getenv("SUBTITLE_STUDIO_INTEGRATION_PROVIDER") == "groq" {
		if os.Getenv("GROQ_API_KEY") == "" {
			t.Skip("missing explicitly configured Groq key")
		}
		req.ASR, req.Translate = "groq", "groq"
	}
	if e := s.start(req); e != nil {
		t.Fatal(e)
	}
	for deadline := time.Now().Add(4 * time.Minute); time.Now().Before(deadline); time.Sleep(150 * time.Millisecond) {
		if j := s.snapshot().Job; !j.Active {
			if j.Stage != "done" || !j.Audio || !j.Subtitle || j.Cues < 1 {
				t.Fatalf("worker not complete: %+v", j)
			}
			reloaded := &Studio{root: s.root}
			reloaded.restore()
			if got := reloaded.snapshot(); got.Job.ID != j.ID || got.Job.Stage != "done" || got.Resume != nil {
				t.Fatalf("restore no completed task: %+v", got)
			}
			return
		}
	}
	t.Fatal("local model pipeline timed out")
}

func TestWorkbenchUIPreview(t *testing.T) {
	address := os.Getenv("SUBTITLE_STUDIO_UI_PREVIEW")
	if address == "" {
		t.Skip("optional loopback UI smoke test")
	}
	host, _, error := net.SplitHostPort(address)
	if error != nil || host != "127.0.0.1" {
		t.Fatal("preview must use IPv4 loopback")
	}
	l, e := net.Listen("tcp", address)
	if e != nil {
		t.Fatal(e)
	}
	t.Log(l.Addr())
	s := fixtureStudio(t)
	if e := s.start(jobRequest{Source: "http://fixture.invalid/wait", ASR: "local", Translate: "bundled"}); e != nil {
		t.Fatal(e)
	}
	waitForState(t, s, func(j Status) bool { return j.Stage == "asr" })
	s.cancel()
	waitForState(t, s, func(j Status) bool { return !j.Active })
	files, _ := fs.Sub(bundled, "web")
	srv := &http.Server{Handler: s.api(http.FileServer(http.FS(files))), ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(l)
	defer srv.Close()
	time.Sleep(4 * time.Minute)
}
