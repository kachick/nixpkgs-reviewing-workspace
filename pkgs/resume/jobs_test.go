package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParseIncompleteJobs(t *testing.T) {
	data := []byte(`{
  "jobs": [
    {"name": "setup", "status": "completed", "conclusion": "success", "url": "https://example.com/1"},
    {"name": "review / x86_64-linux", "status": "completed", "conclusion": "failure", "url": "https://example.com/2"},
    {"name": "review / aarch64-darwin (sandbox=true)", "status": "completed", "conclusion": "cancelled", "url": "https://example.com/3"},
    {"name": "review / aarch64-linux", "status": "completed", "conclusion": "skipped", "url": "https://example.com/4"},
    {"name": "review / aarch64-darwin (sandbox=false)", "status": "queued", "conclusion": "", "url": "https://example.com/6"},
    {"name": "wait-darwin-relaxed", "status": "in_progress", "conclusion": "", "url": "https://example.com/7"},
    {"name": "report / report", "status": "in_progress", "conclusion": "", "url": "https://example.com/5"}
  ]
}`)

	gotFailed, gotPending, err := parseIncompleteJobs(data)
	if err != nil {
		t.Fatalf("parseIncompleteJobs() error = %v", err)
	}

	wantFailed := []runJob{
		{Name: "review / x86_64-linux", Status: "completed", Conclusion: "failure", URL: "https://example.com/2"},
		{Name: "review / aarch64-darwin (sandbox=true)", Status: "completed", Conclusion: "cancelled", URL: "https://example.com/3"},
	}
	wantPending := []runJob{
		{Name: "review / aarch64-darwin (sandbox=false)", Status: "queued", Conclusion: "", URL: "https://example.com/6"},
	}
	if diff := cmp.Diff(wantFailed, gotFailed); diff != "" {
		t.Errorf("parseIncompleteJobs() failed mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantPending, gotPending); diff != "" {
		t.Errorf("parseIncompleteJobs() pending mismatch (-want +got):\n%s", diff)
	}
}

func TestAppendIncompleteJobs(t *testing.T) {
	report := "hello world\n\n---\n\n[Built in this run](https://example.com/run)\n"

	t.Run("keeps report as is without incomplete or pending jobs", func(t *testing.T) {
		if diff := cmp.Diff(report, appendIncompleteJobs(report, nil, nil)); diff != "" {
			t.Errorf("appendIncompleteJobs() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("lists failed jobs", func(t *testing.T) {
		failed := []runJob{
			{Name: "review / aarch64-darwin (sandbox=true)", Status: "completed", Conclusion: "cancelled", URL: "https://example.com/3"},
		}
		want := "hello world\n\n---\n\n[Built in this run](https://example.com/run)\n\nMissing results from these jobs:\n\n- [review / aarch64-darwin (sandbox=true)](https://example.com/3): cancelled\n"
		if diff := cmp.Diff(want, appendIncompleteJobs(report, failed, nil)); diff != "" {
			t.Errorf("appendIncompleteJobs() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("lists failed and pending jobs", func(t *testing.T) {
		failed := []runJob{
			{Name: "review / x86_64-linux", Status: "completed", Conclusion: "failure", URL: "https://example.com/2"},
		}
		pending := []runJob{
			{Name: "review / aarch64-darwin (sandbox=true)", Status: "queued", URL: "https://example.com/3"},
		}
		want := "hello world\n\n---\n\n[Built in this run](https://example.com/run)\n\nMissing results from these jobs:\n\n- [review / x86_64-linux](https://example.com/2): failure\n\nStill running or queued:\n\n- [review / aarch64-darwin (sandbox=true)](https://example.com/3): queued\n"
		if diff := cmp.Diff(want, appendIncompleteJobs(report, failed, pending)); diff != "" {
			t.Errorf("appendIncompleteJobs() mismatch (-want +got):\n%s", diff)
		}
	})
}
