package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A warm studio with 24 previous jobs and 64 KiB of transcript per checkpoint.
func BenchmarkIdleStatus(b *testing.B) {
	root := b.TempDir()
	checkpoint := []byte(`{"total_chunks":12,"chunks_done":6,"cues":120,"zh_rows":[{"message":"` + strings.Repeat("x", 64*1024) + `"}]}`)
	for i := range 24 {
		dir := filepath.Join(root, "jobs", fmt.Sprintf("%012x", i))
		if err := os.MkdirAll(dir, 0700); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "checkpoint.json"), checkpoint, 0600); err != nil {
			b.Fatal(err)
		}
	}
	s := &Studio{root: root}
	s.restore()
	h := s.api(http.NotFoundHandler())
	r := httptest.NewRequest("GET", "http://wails.localhost/api/status", nil)
	r.Header.Set("X-Subtitle-Client", "1")
	h.ServeHTTP(httptest.NewRecorder(), r)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
}
