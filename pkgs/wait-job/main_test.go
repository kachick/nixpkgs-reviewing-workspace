package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestFindJobStatus(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    string
		wantErr bool
	}{
		{
			name:    "ignores non-review waiter job",
			payload: `[{"jobs":[{"name":"wait-darwin-relaxed","status":"in_progress"}]}]`,
			want:    "missing",
		},
		{
			name:    "matches queued target job",
			payload: `[{"jobs":[{"name":"wait-darwin-relaxed","status":"in_progress"},{"name":"review (aarch64-darwin (sandbox=true), macos-26, true, ARM64-macOS-sandbox-true) / aarch64-darwin (sandbox=true)","status":"queued"}]}]`,
			want:    "queued",
		},
		{
			name:    "matches target job across paginated responses",
			payload: `[{"jobs":[{"name":"review / x86_64-linux","status":"in_progress"}]},{"jobs":[{"name":"review / aarch64-darwin (sandbox=true)","status":"in_progress"}]}]`,
			want:    "in_progress",
		},
		{
			name:    "matches completed target job",
			payload: `[{"jobs":[{"name":"review / aarch64-darwin (sandbox=true)","status":"completed"}]}]`,
			want:    "completed",
		},
		{
			name:    "returns error on invalid json",
			payload: `{invalid`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := findJobStatus([]byte(tt.payload), "review", "aarch64-darwin (sandbox=true)")
			if (err != nil) != tt.wantErr {
				t.Fatalf("findJobStatus() error = %v, wantErr = %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Fatalf("findJobStatus() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWaitForJob(t *testing.T) {
	cfg := config{
		jobPrefix:   "review",
		jobContains: "aarch64-darwin (sandbox=true)",
		interval:    time.Second,
		maxErrors:   3,
	}
	noopSleep := func(context.Context, time.Duration) error { return nil }

	t.Run("polls until in_progress", func(t *testing.T) {
		responses := []string{
			`[{"jobs":[{"name":"wait-darwin-relaxed","status":"in_progress"}]}]`,
			`[{"jobs":[{"name":"review / aarch64-darwin (sandbox=true)","status":"queued"}]}]`,
			`[{"jobs":[{"name":"review / aarch64-darwin (sandbox=true)","status":"in_progress"}]}]`,
		}
		calls := 0
		var logs bytes.Buffer
		err := waitForJob(
			context.Background(),
			cfg,
			func(context.Context) ([]byte, error) {
				resp := responses[calls]
				calls++
				return []byte(resp), nil
			},
			noopSleep,
			&logs,
		)
		if err != nil {
			t.Fatalf("waitForJob() unexpected error: %v", err)
		}
		if calls != 3 {
			t.Fatalf("calls = %d, want 3", calls)
		}
	})

	t.Run("resets error count after recovery", func(t *testing.T) {
		calls := 0
		var logs bytes.Buffer
		err := waitForJob(
			context.Background(),
			cfg,
			func(context.Context) ([]byte, error) {
				calls++
				switch calls {
				case 1, 2, 4:
					return nil, errors.New("temporary failure")
				case 3:
					return []byte(`[{"jobs":[{"name":"review / aarch64-darwin (sandbox=true)","status":"queued"}]}]`), nil
				default:
					return []byte(`[{"jobs":[{"name":"review / aarch64-darwin (sandbox=true)","status":"completed"}]}]`), nil
				}
			},
			noopSleep,
			&logs,
		)
		if err != nil {
			t.Fatalf("waitForJob() unexpected error: %v", err)
		}
		if calls != 5 {
			t.Fatalf("calls = %d, want 5", calls)
		}
	})

	t.Run("fails after max consecutive errors", func(t *testing.T) {
		calls := 0
		var logs bytes.Buffer
		err := waitForJob(
			context.Background(),
			cfg,
			func(context.Context) ([]byte, error) {
				calls++
				return nil, errors.New("api down")
			},
			noopSleep,
			&logs,
		)
		if err == nil {
			t.Fatal("waitForJob() expected error, got nil")
		}
		if calls != cfg.maxErrors {
			t.Fatalf("calls = %d, want %d", calls, cfg.maxErrors)
		}
	})
}
