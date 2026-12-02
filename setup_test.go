package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestFirstRunAndServiceVault(t *testing.T) {
	t.Setenv("GROQ_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	s := &Studio{root: t.TempDir()}
	if v := s.setupSnapshot(); v.LocalASR || v.LocalTR || v.Groq || v.OpenAI || len(v.Profiles) > 0 {
		t.Fatalf("fresh state unexpectedly preconfigured: %+v", v)
	}
	const key = "fixture-input-never-stored-unencrypted"
	s.services.check = func(_ context.Context, base, model, asr, keyIn string) error {
		if base != groqURL || model != groqChat || asr != groqASR {
			t.Fatalf("wrong preset: %s %s %s", base, model, asr)
		}
		if keyIn != key {
			return errors.New("API Key 无效。")
		}
		return nil
	}
	ctx := context.Background()
	if _, e := s.saveService(ctx, serviceInput{Kind: "groq", Key: "incorrect"}); e == nil {
		t.Fatal("invalid key accepted")
	}
	if s.setupSnapshot().Groq {
		t.Fatal("failed check activated provider")
	}
	if id, e := s.saveService(ctx, serviceInput{Kind: "groq", Key: key}); e != nil || id != "groq" {
		t.Fatalf("save: %s %v", id, e)
	}
	next := &Studio{root: s.root}
	if !next.setupSnapshot().Groq {
		t.Fatal("saved preset not available after restart")
	}
	stored, e := os.ReadFile(vaultPath(s.root))
	if e != nil || strings.Contains(string(stored), key) {
		t.Fatal("expected encrypted local credential storage")
	}
	public, _ := json.Marshal(next.setupSnapshot())
	v, _ := readVault(s.root)
	if strings.Contains(string(public), key) || v.Groq == "" || strings.Contains(string(public), v.Groq) {
		t.Fatal("setup response leaked credentials")
	}
	job := jobConfig{ASR: "groq", Translate: "groq"}
	if e := next.fillService(&job); e != nil || job.ASRToken != key || job.TRToken != key {
		t.Fatal("preset not wired to both pipeline stages")
	}
	if e := s.removeService("groq"); e != nil || s.setupSnapshot().Groq {
		t.Fatalf("remove: %v", e)
	}
}

func TestCustomServiceConfiguration(t *testing.T) {
	s := &Studio{root: t.TempDir()}
	expectedKey := "test-key"
	s.services.check = func(_ context.Context, base, model, asr, key string) error {
		if key != expectedKey || model != "org/model-1" || asr != "" {
			t.Fatal("wrong model profile parameters")
		}
		return nil
	}
	p := serviceInput{Kind: "custom", Name: "Local profile", URL: "http://127.0.0.1:11434/v1/chat/completions/", Model: "org/model-1", Key: expectedKey}
	id, e := s.saveService(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	if got := s.setupSnapshot().Profiles; !reflect.DeepEqual(got, []serviceProfile{{id, p.Name, "http://127.0.0.1:11434/v1", p.Model}}) {
		t.Fatalf("profiles: %+v", got)
	}
	j := jobConfig{ASR: "local", Translate: id}
	if e = s.fillService(&j); e != nil || j.TRToken != expectedKey || j.TRModel != p.Model {
		t.Fatal("profile was not wired to worker")
	}
	expectedKey = ""
	p.ID, p.URL, p.Key = id, "https://replacement.example/v1", ""
	if _, e = s.saveService(context.Background(), p); e != nil {
		t.Fatal(e)
	}
	if e = s.fillService(&j); e != nil || j.TRToken != "" {
		t.Fatal("secret reused at another origin")
	}
	for _, raw := range []string{"http://custom.example/v1", "https://user:pass@host.com", "https://example.net/?x=y", "file:///input", "https://example.net#frag"} {
		if _, e = normalizeAPI(raw); e == nil {
			t.Fatalf("unexpected API URL %q", raw)
		}
	}
}

func TestSetupOnlySendsBuiltInSamples(t *testing.T) {
	var paths []string
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("missing bearer credential")
		}
		switch r.URL.Path {
		case "/audio/transcriptions":
			f, _, e := r.FormFile("file")
			if e != nil {
				t.Error(e)
				http.Error(w, "bad", 400)
				return
			}
			defer f.Close()
			b := make([]byte, 4)
			_, _ = f.Read(b)
			if string(b) != "RIFF" || r.FormValue("language") != "ja" {
				t.Error("missing synthetic audio")
			}
			_, _ = w.Write([]byte("{\"text\":\"\",\"segments\":[]}"))
		case "/chat/completions":
			var q struct{ Messages []struct{ Content string } }
			_ = json.NewDecoder(r.Body).Decode(&q)
			if len(q.Messages) != 2 || !strings.Contains(q.Messages[1].Content, "おはようございます") {
				t.Error("sample is not the built-in text")
			}
			_, _ = w.Write([]byte("{\"choices\":[{\"message\":{\"content\":\"{\\\"translations\\\":[{\\\"id\\\":1,\\\"text\\\":\\\"早上好\\\"}]}\"}}]}"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer endpoint.Close()
	if e := verifyModel(context.Background(), endpoint.URL, "model", "test-asr", "test-only"); e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(paths, []string{"/audio/transcriptions", "/chat/completions"}) {
		t.Fatalf("requests %v", paths)
	}
}

func TestBundledRuntimeDiscovery(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root)
	exe := filepath.Join(root, "install")
	models := filepath.Join(root, "user")
	put := func(dir, name string) {
		if e := os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(dir, name), []byte("placeholder"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put(filepath.Join(exe, "runtime", "python"), "python.exe")
	s := &Studio{root: filepath.Join(root, "appdata"), tools: filepath.Join(exe, "tools")}
	put(s.tools, "url_to_srt.py")
	s.discover(exe, models)
	v := s.setupSnapshot()
	if !v.Python || v.FFmpeg || v.LocalASR || v.LocalTR {
		t.Fatalf("not fresh: %+v", v)
	}
	bin := filepath.Join(s.root, "runtime", "ffmpeg-"+ffmpegSHA256[:12])
	put(bin, "ffmpeg.exe")
	put(bin, "ffprobe.exe")
	s.refreshRuntime()
	if p, e := s.runtimePath(jobConfig{ASR: "groq", Translate: "groq"}); p != bin || e != nil {
		t.Fatalf("portable media tools: %s %v", p, e)
	}
	if _, e := s.runtimePath(jobConfig{ASR: "local", Translate: "bundled"}); e == nil {
		t.Fatal("accepted missing local models")
	}
}

func TestMediaUnpackAllowlist(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "fixture.zip")
	f, e := os.Create(p)
	if e != nil {
		t.Fatal(e)
	}
	z := zip.NewWriter(f)
	for _, name := range []string{"archive/bin/ffmpeg.exe", "archive/bin/ffprobe.exe", "../../elsewhere.cmd", "archive/bin/foo.dll"} {
		w, e := z.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		_, _ = w.Write([]byte("fixture"))
	}
	_ = z.Close()
	_ = f.Close()
	dst := filepath.Join(tmp, "bin")
	_ = os.Mkdir(dst, 0700)
	if e := unpackMedia(p, dst); e != nil {
		t.Fatal(e)
	}
	items, e := os.ReadDir(dst)
	if e != nil || len(items) != 2 {
		t.Fatal("unexpected files extracted")
	}
}

func TestSetupUIFixture(t *testing.T) {
	addr := os.Getenv("SUBTITLE_SETUP_UI")
	if addr == "" {
		t.Skip("optional loopback browser fixture")
	}
	host, _, e := net.SplitHostPort(addr)
	if e != nil || host != "127.0.0.1" {
		t.Fatal("only loopback allowed")
	}
	l, e := net.Listen("tcp", addr)
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("GROQ_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	s := fixtureStudio(t)
	s.runtime.pythonOK = true
	s.runtime.ffOK = true
	s.services.check = func(_ context.Context, base, model, asr, key string) error {
		if key == "wrong" {
			return errors.New("API Key 无效，请重新复制。")
		}
		if key != "fixture-key" && asr != "" {
			return errors.New("missing fixture key")
		}
		return nil
	}
	b, _ := fs.Sub(bundled, "web")
	server := &http.Server{Handler: s.api(http.FileServer(http.FS(b)))}
	go server.Serve(l)
	defer server.Close()
	t.Log(l.Addr())
	time.Sleep(5 * time.Minute)
}

func TestGroqSetupLive(t *testing.T) {
	if os.Getenv("SUBTITLE_GROQ_TEST") != "1" {
		t.Skip("opt-in; sends a synthetic sample to the configured Groq account")
	}
	key := os.Getenv("GROQ_API_KEY")
	if key == "" {
		t.Skip("no Groq API Key")
	}
	if e := verifyModel(context.Background(), groqURL, groqChat, groqASR, key); e != nil {
		t.Fatal(e)
	}
}
