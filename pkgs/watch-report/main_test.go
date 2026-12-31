package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEvaluateJobs(t *testing.T) {
	t.Run("not done while review job is queued", func(t *testing.T) {
		data := []byte(`[{"jobs": [
			{"id": 1, "name": "setup", "status": "completed", "conclusion": "success", "html_url": "https://example.com/1"},
			{"id": 2, "name": "review / x86_64-linux", "status": "completed", "conclusion": "success", "html_url": "https://example.com/2"},
			{"id": 3, "name": "review / aarch64-darwin (sandbox=true)", "status": "queued", "conclusion": "", "html_url": "https://example.com/3"},
			{"id": 4, "name": "report", "status": "in_progress", "conclusion": "", "html_url": "https://example.com/4"}
		]}]`)

		got, err := evaluateJobs(data, false)
		if err != nil {
			t.Fatalf("evaluateJobs() error = %v", err)
		}
		if got.allDone {
			t.Errorf("allDone = true, want false")
		}
		if got.completedSig != "2:success" {
			t.Errorf("completedSig = %q, want %q", got.completedSig, "2:success")
		}
		if len(got.pending) != 1 || got.pending[0].Name != "review / aarch64-darwin (sandbox=true)" {
			t.Errorf("pending = %+v, want darwin queued", got.pending)
		}
	})

	t.Run("waits when darwin relaxed is expected but not created yet", func(t *testing.T) {
		data := []byte(`[{"jobs": [
			{"id": 1, "name": "setup", "status": "completed", "conclusion": "success", "html_url": "https://example.com/1"},
			{"id": 2, "name": "review / x86_64-linux", "status": "completed", "conclusion": "success", "html_url": "https://example.com/2"},
			{"id": 3, "name": "wait-darwin-relaxed", "status": "completed", "conclusion": "success", "html_url": "https://example.com/3"},
			{"id": 4, "name": "report", "status": "in_progress", "conclusion": "", "html_url": "https://example.com/4"}
		]}]`)

		got, err := evaluateJobs(data, true)
		if err != nil {
			t.Fatalf("evaluateJobs() error = %v", err)
		}
		if got.allDone {
			t.Errorf("allDone = true, want false while sandbox=false job is absent")
		}
	})

	t.Run("done once all expected review jobs complete", func(t *testing.T) {
		data := []byte(`[{"jobs": [
			{"id": 1, "name": "setup", "status": "completed", "conclusion": "success", "html_url": "https://example.com/1"},
			{"id": 2, "name": "review / x86_64-linux", "status": "completed", "conclusion": "success", "html_url": "https://example.com/2"},
			{"id": 3, "name": "review / aarch64-darwin (sandbox=false)", "status": "completed", "conclusion": "failure", "html_url": "https://example.com/3"},
			{"id": 4, "name": "report", "status": "in_progress", "conclusion": "", "html_url": "https://example.com/4"}
		]}]`)

		got, err := evaluateJobs(data, true)
		if err != nil {
			t.Fatalf("evaluateJobs() error = %v", err)
		}
		if !got.allDone {
			t.Errorf("allDone = false, want true")
		}
		if got.completedSig != "2:success,3:failure" {
			t.Errorf("completedSig = %q, want %q", got.completedSig, "2:success,3:failure")
		}
		if len(got.failed) != 1 || got.failed[0].Conclusion != "failure" {
			t.Errorf("failed = %+v, want 1 failure", got.failed)
		}
	})
}

func TestWatchAndUpdate(t *testing.T) {
	polls := [][]byte{
		[]byte(`[{"jobs": [
			{"id": 1, "name": "setup", "status": "completed", "conclusion": "success", "html_url": "https://example.com/1"},
			{"id": 2, "name": "review / x86_64-linux", "status": "in_progress", "conclusion": "", "html_url": "https://example.com/2"},
			{"id": 3, "name": "review / aarch64-darwin (sandbox=true)", "status": "queued", "conclusion": "", "html_url": "https://example.com/3"}
		]}]`),
		[]byte(`[{"jobs": [
			{"id": 1, "name": "setup", "status": "completed", "conclusion": "success", "html_url": "https://example.com/1"},
			{"id": 2, "name": "review / x86_64-linux", "status": "completed", "conclusion": "success", "html_url": "https://example.com/2"},
			{"id": 3, "name": "review / aarch64-darwin (sandbox=true)", "status": "queued", "conclusion": "", "html_url": "https://example.com/3"}
		]}]`),
		[]byte(`[{"jobs": [
			{"id": 1, "name": "setup", "status": "completed", "conclusion": "success", "html_url": "https://example.com/1"},
			{"id": 2, "name": "review / x86_64-linux", "status": "completed", "conclusion": "success", "html_url": "https://example.com/2"},
			{"id": 3, "name": "review / aarch64-darwin (sandbox=true)", "status": "completed", "conclusion": "success", "html_url": "https://example.com/3"}
		]}]`),
	}

	pollIdx := 0
	var updates []string
	var summaries []string
	closed := false
	var logBuf bytes.Buffer

	err := watchAndUpdate(
		context.Background(),
		config{
			repo:      "kachick/nixpkgs-reviewing-workspace",
			runID:     "999",
			title:     "NixOS/nixpkgs#1",
			serverURL: "https://github.com",
			interval:  time.Millisecond,
			maxErrors: 2,
		},
		deps{
			fetchJobs: func(context.Context) ([]byte, error) {
				b := polls[pollIdx]
				pollIdx++
				return b, nil
			},
			runResume: func(context.Context) (string, error) {
				return "report #" + strings.Repeat("x", len(updates)+1) + "\n", nil
			},
			createIssue: func(_ context.Context, body string) (string, error) {
				if !strings.Contains(body, "Waiting for the first review job") {
					t.Errorf("unexpected initial body: %q", body)
				}
				return "https://github.com/kachick/nixpkgs-reviewing-workspace/issues/10", nil
			},
			updateIssue: func(_ context.Context, _ string, body string) error {
				updates = append(updates, body)
				return nil
			},
			closeIssue: func(context.Context, string) error {
				closed = true
				return nil
			},
			sleep: func(context.Context, time.Duration) error {
				return nil
			},
			writeSummary: func(s string) error {
				summaries = append(summaries, s)
				return nil
			},
			logw: &logBuf,
		},
	)
	if err != nil {
		t.Fatalf("watchAndUpdate() error = %v", err)
	}
	if !closed {
		t.Errorf("issue was not closed")
	}
	wantUpdates := []string{"report #x\n", "report #xx\n"}
	if !slices.Equal(wantUpdates, updates) {
		t.Errorf("updates = %q, want %q", updates, wantUpdates)
	}
	if len(summaries) != 2 || !strings.Contains(summaries[0], "/issues/10") || summaries[1] != "report #xx\n" {
		t.Errorf("unexpected summaries: %+v", summaries)
	}
}

func TestWatchAndUpdateBlocksLeak(t *testing.T) {
	var updatedBody string
	var summaries []string
	var logBuf bytes.Buffer

	err := watchAndUpdate(
		context.Background(),
		config{
			repo:      "kachick/nixpkgs-reviewing-workspace",
			runID:     "999",
			title:     "NixOS/nixpkgs#1",
			serverURL: "https://github.com",
			interval:  time.Millisecond,
			maxErrors: 2,
		},
		deps{
			fetchJobs: func(context.Context) ([]byte, error) {
				return []byte(`[{"jobs": [
					{"id": 1, "name": "review / x86_64-linux", "status": "completed", "conclusion": "success", "html_url": "https://example.com/1"}
				]}]`), nil
			},
			runResume: func(context.Context) (string, error) {
				return "secret", errors.New("exit status 1: Secret leak check failed for combined report")
			},
			createIssue: func(context.Context, string) (string, error) {
				return "https://github.com/kachick/nixpkgs-reviewing-workspace/issues/11", nil
			},
			updateIssue: func(_ context.Context, _ string, body string) error {
				updatedBody = body
				return nil
			},
			closeIssue:   func(context.Context, string) error { return nil },
			sleep:        func(context.Context, time.Duration) error { return nil },
			writeSummary: func(s string) error { summaries = append(summaries, s); return nil },
			logw:         &logBuf,
		},
	)
	if err != nil {
		t.Fatalf("watchAndUpdate() error = %v", err)
	}
	if !strings.Contains(updatedBody, "potential secret leak") {
		t.Errorf("expected leak warning in body, got %q", updatedBody)
	}
	if len(summaries) != 1 {
		t.Errorf("expected only issue link summary when leak detected, got %+v", summaries)
	}
}

func TestFormatStatusBodySeparatesWorkspaceInfo(t *testing.T) {
	got := formatStatusBody(
		"Waiting...",
		"https://example.com/run/1",
		[]runJob{{Name: "review / x86_64-linux", HTMLURL: "https://example.com/j/1", Conclusion: "failure"}},
		[]runJob{{Name: "review / aarch64-linux", HTMLURL: "https://example.com/j/2", Status: "queued"}},
	)
	for _, want := range []string{
		"Waiting...\n\n---\n\n[Built in this run](https://example.com/run/1)\n\n---\n\n<!-- Workspace-only notes below. Do not paste upstream. -->\n\n## Workspace Info (Do not paste upstream)",
		"### Incomplete Jobs",
		"- [review / x86_64-linux](https://example.com/j/1): failure",
		"- [review / aarch64-linux](https://example.com/j/2): queued",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("formatStatusBody() missing %q:\n%s", want, got)
		}
	}
}
