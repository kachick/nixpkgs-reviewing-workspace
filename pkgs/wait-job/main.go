package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

type jobsPage struct {
	Jobs []runJob `json:"jobs"`
}

type runJob struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type config struct {
	repo        string
	runID       string
	jobPrefix   string
	jobContains string
	interval    time.Duration
	maxErrors   int
}

func findJobStatus(data []byte, prefix, substr string) (string, error) {
	var pages []jobsPage
	if err := json.Unmarshal(data, &pages); err != nil {
		return "", err
	}

	for _, page := range pages {
		for _, job := range page.Jobs {
			if strings.HasPrefix(job.Name, prefix) && strings.Contains(job.Name, substr) {
				if job.Status == "" {
					return "missing", nil
				}
				return job.Status, nil
			}
		}
	}
	return "missing", nil
}

func waitForJob(
	ctx context.Context,
	cfg config,
	fetch func(context.Context) ([]byte, error),
	sleep func(context.Context, time.Duration) error,
	logw io.Writer,
) error {
	consecutiveErrors := 0
	for {
		data, err := fetch(ctx)
		if err != nil {
			consecutiveErrors++
			fmt.Fprintf(logw, "Failed to fetch jobs (%d/%d): %v\n", consecutiveErrors, cfg.maxErrors, err)
			if consecutiveErrors >= cfg.maxErrors {
				return fmt.Errorf("exceeded %d consecutive fetch errors: %w", cfg.maxErrors, err)
			}
			if err := sleep(ctx, cfg.interval); err != nil {
				return err
			}
			continue
		}

		consecutiveErrors = 0
		status, err := findJobStatus(data, cfg.jobPrefix, cfg.jobContains)
		if err != nil {
			return fmt.Errorf("parse jobs response: %w", err)
		}
		fmt.Fprintf(logw, "%s status: %s\n", cfg.jobContains, status)

		switch status {
		case "in_progress", "completed":
			fmt.Fprintf(logw, "Proceeding after %s reached %s.\n", cfg.jobContains, status)
			return nil
		default:
			if err := sleep(ctx, cfg.interval); err != nil {
				return err
			}
		}
	}
}

func fetchRunJobs(ctx context.Context, repo, runID string) ([]byte, error) {
	endpoint := fmt.Sprintf("repos/%s/actions/runs/%s/jobs", repo, runID)
	cmd := exec.CommandContext(ctx, "gh", "api", "-X", "GET", endpoint, "--paginate", "--slurp")
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return nil, fmt.Errorf("gh api failed: %w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return nil, fmt.Errorf("gh api failed: %w", err)
	}
	return out, nil
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func main() {
	var cfg config
	flag.StringVar(&cfg.repo, "repo", "", "GitHub repository (owner/name)")
	flag.StringVar(&cfg.runID, "run-id", "", "GitHub Actions run ID")
	flag.StringVar(&cfg.jobPrefix, "job-prefix", "review", "Required prefix of target job name")
	flag.StringVar(&cfg.jobContains, "job-contains", "", "Required substring of target job name")
	flag.DurationVar(&cfg.interval, "interval", 30*time.Second, "Polling interval")
	flag.IntVar(&cfg.maxErrors, "max-errors", 5, "Maximum consecutive API errors before failing")
	flag.Parse()

	if cfg.repo == "" || cfg.runID == "" || cfg.jobContains == "" {
		fmt.Fprintln(os.Stderr, "repo, run-id, and job-contains are required")
		os.Exit(2)
	}
	if cfg.maxErrors < 1 {
		fmt.Fprintln(os.Stderr, "max-errors must be at least 1")
		os.Exit(2)
	}

	ctx := context.Background()
	err := waitForJob(
		ctx,
		cfg,
		func(ctx context.Context) ([]byte, error) {
			return fetchRunJobs(ctx, cfg.repo, cfg.runID)
		},
		sleepWithContext,
		os.Stdout,
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
