package main

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

// The test binary can stand in for the Python executable. It uses the same
// subprocess and JSON-line protocol without models, network or timing mocks.
func TestMain(m *testing.M) {
	if len(os.Args) == 5 && os.Args[1] == "-X" && os.Getenv("SUBTITLE_STUDIO_FIXTURE_PROCESS") == "1" {
		var p struct {
			Source    string
			AudioOnly bool
			Mode      string
		}
		if json.NewDecoder(os.Stdin).Decode(&p) != nil {
			os.Exit(1)
		}
		switch p.Source {
		case "http://fixture.invalid/wait":
			fmt.Println(`{"stage":"asr","message":"fixture waiting"}`)
			time.Sleep(time.Minute)
		case "http://fixture.invalid/exit":
			return
		default:
			fmt.Printf("{\"stage\":\"done\",\"message\":\"%s/%t\"}\n", p.Mode, p.AudioOnly)
		}
		return
	}
	os.Exit(m.Run())
}

func fixtureStudio(t *testing.T) *Studio {
	t.Helper()
	t.Setenv("SUBTITLE_STUDIO_FIXTURE_PROCESS", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := &Studio{root: t.TempDir(), tools: "fixture", python: exe}
	t.Cleanup(s.cancel)
	return s
}

func waitForState(t *testing.T, s *Studio, check func(Status) bool) Status {
	t.Helper()
	for until := time.Now().Add(12 * time.Second); time.Now().Before(until); {
		s.Lock()
		st := s.status
		s.Unlock()
		if check(st) {
			return st
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for job state")
	return Status{}
}

func TestWorkerCancellationAndEarlyExit(t *testing.T) {
	s := fixtureStudio(t)
	request := func(src string) jobRequest {
		return jobRequest{Source: "http://fixture.invalid/" + src, ASR: "local", Translate: "bundled"}
	}
	if err := s.start(request("wait")); err != nil {
		t.Fatal(err)
	}
	waitForState(t, s, func(st Status) bool { return st.Stage == "asr" })
	if err := s.start(request("second")); err == nil {
		t.Fatal("allowed overlapping workers")
	}
	s.cancel()
	waitForState(t, s, func(st Status) bool { return st.Stage == "cancelled" && !st.Active })
	if err := s.start(request("exit")); err != nil {
		t.Fatal(err)
	}
	st := waitForState(t, s, func(st Status) bool { return !st.Active })
	if st.Stage != "error" {
		t.Fatalf("clean exit without terminal event reported as %q", st.Stage)
	}
}
