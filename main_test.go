package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPIRequiresSameOrigin(t *testing.T) {
	s := &Studio{}
	h := s.api(http.NotFoundHandler())
	for _, tc := range []struct {
		header, origin string
		status         int
	}{
		{"1", "http://wails.localhost", 200}, {"1", "http://remote.example", 403}, {"", "", 403},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "http://wails.localhost/api/status", nil)
		req.Header.Set("X-Subtitle-Client", tc.header)
		req.Header.Set("Origin", tc.origin)
		h.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Errorf("origin=%q: got %d want %d", tc.origin, w.Code, tc.status)
		}
	}
}

func TestResumeCheckpointDetection(t *testing.T) {
	root := t.TempDir()
	// Legacy incomplete job (chunks.csv + subtitle.srt without checkpoint.json).
	legacyID := "6773bb86ca75"
	legacyDir := filepath.Join(root, "jobs", legacyID)
	if err := os.MkdirAll(legacyDir, 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(legacyDir, "audio-00000.flac"), make([]byte, 256), 0600)
	os.WriteFile(filepath.Join(legacyDir, "audio-00001.flac"), make([]byte, 256), 0600)
	os.WriteFile(filepath.Join(legacyDir, "audio-00002.flac"), make([]byte, 256), 0600)
	os.WriteFile(filepath.Join(legacyDir, "chunks.csv"), []byte("audio-00000.flac,0.000000,300.000000\naudio-00001.flac,300.000000,600.000000\naudio-00002.flac,600.000000,900.000000\n"), 0600)
	os.WriteFile(filepath.Join(legacyDir, "subtitle.srt"), []byte("1\n00:04:50,000 --> 00:05:00,000\n第一段\n\n2\n00:09:40,000 --> 00:10:00,000\n第二段\n"), 0600)

	s := &Studio{root: root, tools: "dummy-tools", python: "dummy-py"}
	s.restore()
	h := s.api(http.NotFoundHandler())

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "http://wails.localhost/api/status", nil)
	req.Header.Set("X-Subtitle-Client", "1")
	req.Header.Set("Origin", "http://wails.localhost")
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"6773bb86ca75"`) || !strings.Contains(w.Body.String(), `"doneChunks":2`) || !strings.Contains(w.Body.String(), `"totalChunks":3`) {
		t.Fatalf("unexpected resume payload: %d %s", w.Code, w.Body.String())
	}

	// Reject path-traversal resumeId.
	badReq := httptest.NewRequest("POST", "http://wails.localhost/api/start", strings.NewReader(`{"asr":"local","translate":"bundled","resumeId":"../evil"}`))
	badReq.Header.Set("X-Subtitle-Client", "1")
	badReq.Header.Set("Origin", "http://wails.localhost")
	wBad := httptest.NewRecorder()
	h.ServeHTTP(wBad, badReq)
	if wBad.Code != 400 {
		t.Fatalf("expected 400 for invalid resumeId, got %d %s", wBad.Code, wBad.Body.String())
	}
}
