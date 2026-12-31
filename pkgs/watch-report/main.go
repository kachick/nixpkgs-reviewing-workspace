package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/kachick/nixpkgs-reviewing-workspace/internal/reviewmeta"
)

type jobsPage struct {
	Jobs []runJob `json:"jobs"`
}

type runJob struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
}

type jobSnapshot struct {
	completedSig string
	allDone      bool
	failed       []runJob
	pending      []runJob
}

type config struct {
	repo              string
	runID             string
	title             string
	label             string
	serverURL         string
	resumeBin         string
	expectDarwinRelax bool
	interval          time.Duration
	maxErrors         int
	stepSummaryPath   string
}

type deps struct {
	fetchJobs    func(context.Context) ([]byte, error)
	runResume    func(context.Context) (string, error)
	createIssue  func(context.Context, string) (string, error)
	updateIssue  func(context.Context, string, string) error
	closeIssue   func(context.Context, string) error
	sleep        func(context.Context, time.Duration) error
	writeSummary func(string) error
	logw         io.Writer
}

func isReportJob(name string) bool {
	return strings.HasPrefix(name, "report")
}

func isAuxiliaryJob(name string) bool {
	return name == "setup" || strings.HasPrefix(name, "wait-") || isReportJob(name)
}

func evaluateJobs(data []byte, expectDarwinRelax bool) (jobSnapshot, error) {
	var pages []jobsPage
	if err := json.Unmarshal(data, &pages); err != nil {
		return jobSnapshot{}, err
	}

	var completedKeys []string
	var snap jobSnapshot
	snap.allDone = true
	seenDarwinRelax := false
	seenReviewJob := false
	setupFailed := false
	sawAnyJob := false

	for _, page := range pages {
		for _, job := range page.Jobs {
			sawAnyJob = true
			if isReportJob(job.Name) {
				continue
			}

			if strings.Contains(job.Name, "sandbox=false") {
				seenDarwinRelax = true
			}

			if job.Name == "setup" && job.Status == "completed" && job.Conclusion != "success" {
				setupFailed = true
			}

			if job.Status != "completed" {
				snap.allDone = false
				if !isAuxiliaryJob(job.Name) {
					snap.pending = append(snap.pending, job)
				}
				continue
			}

			if isAuxiliaryJob(job.Name) {
				continue
			}

			seenReviewJob = true
			completedKeys = append(completedKeys, fmt.Sprintf("%d:%s", job.ID, job.Conclusion))
			switch job.Conclusion {
			case "success", "skipped":
			default:
				snap.failed = append(snap.failed, job)
			}
		}
	}

	if !sawAnyJob {
		snap.allDone = false
	}
	if !seenReviewJob && !setupFailed {
		snap.allDone = false
	}
	// GitHub may create review-darwin-relaxed slightly after wait-darwin-relaxed finishes.
	if expectDarwinRelax && !seenDarwinRelax && !setupFailed {
		snap.allDone = false
	}

	slices.Sort(completedKeys)
	snap.completedSig = strings.Join(completedKeys, ",")
	return snap, nil
}

func buildRunURL(serverURL, repo, runID string) string {
	return fmt.Sprintf("%s/%s/actions/runs/%s", strings.TrimRight(serverURL, "/"), repo, runID)
}

func toJobStatuses(jobs []runJob) []reviewmeta.JobStatus {
	out := make([]reviewmeta.JobStatus, 0, len(jobs))
	for _, job := range jobs {
		out = append(out, reviewmeta.JobStatus{
			Name:       job.Name,
			URL:        job.HTMLURL,
			Status:     job.Status,
			Conclusion: job.Conclusion,
		})
	}
	return out
}

func formatStatusBody(message, runURL string, failed, pending []runJob) string {
	base := fmt.Sprintf("%s\n\n---\n\n[Built in this run](%s)\n", message, runURL)
	jobsSection := reviewmeta.FormatIncompleteJobsSection(toJobStatuses(failed), toJobStatuses(pending))
	return reviewmeta.AppendWorkspaceSection(base, jobsSection)
}

func isLeakError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Secret leak check failed")
}

func watchAndUpdate(ctx context.Context, cfg config, d deps) error {
	runURL := buildRunURL(cfg.serverURL, cfg.repo, cfg.runID)
	var issueURL string
	lastSig := ""
	initialized := false
	consecutiveErrors := 0

	for {
		data, err := d.fetchJobs(ctx)
		if err != nil {
			consecutiveErrors++
			fmt.Fprintf(d.logw, "Failed to fetch jobs (%d/%d): %v\n", consecutiveErrors, cfg.maxErrors, err)
			if consecutiveErrors >= cfg.maxErrors {
				return fmt.Errorf("exceeded %d consecutive fetch errors: %w", cfg.maxErrors, err)
			}
			if err := d.sleep(ctx, cfg.interval); err != nil {
				return err
			}
			continue
		}
		consecutiveErrors = 0

		snap, err := evaluateJobs(data, cfg.expectDarwinRelax)
		if err != nil {
			return fmt.Errorf("parse jobs response: %w", err)
		}

		if !initialized {
			initialBody := formatStatusBody("Waiting for the first review job to finish...", runURL, snap.failed, snap.pending)
			issueURL, err = d.createIssue(ctx, initialBody)
			if err != nil {
				return fmt.Errorf("create report issue: %w", err)
			}
			initialized = true
			fmt.Fprintf(d.logw, "Created report issue: %s\n", issueURL)
			if err := d.writeSummary(fmt.Sprintf("Live report issue: %s\n\n", issueURL)); err != nil {
				fmt.Fprintf(d.logw, "Warning: failed to write issue link to step summary: %v\n", err)
			}
		}

		shouldUpdate := snap.completedSig != lastSig || snap.allDone
		if shouldUpdate && (snap.completedSig != "" || snap.allDone) {
			body, resumeErr := d.runResume(ctx)
			leakDetected := isLeakError(resumeErr)
			if resumeErr != nil {
				fmt.Fprintf(d.logw, "resume returned error: %v\n", resumeErr)
				if leakDetected {
					body = formatStatusBody("Report output was blocked because a potential secret leak was detected.", runURL, snap.failed, snap.pending)
				} else {
					body = formatStatusBody("No review reports are available yet.", runURL, snap.failed, snap.pending)
				}
			}

			if err := d.updateIssue(ctx, issueURL, body); err != nil {
				fmt.Fprintf(d.logw, "Warning: failed to update issue: %v\n", err)
			} else {
				lastSig = snap.completedSig
				fmt.Fprintf(d.logw, "Updated report issue (sig=%q, allDone=%v)\n", snap.completedSig, snap.allDone)
			}

			if snap.allDone {
				if !leakDetected && resumeErr == nil {
					if err := d.writeSummary(body); err != nil {
						fmt.Fprintf(d.logw, "Warning: failed to write final report to step summary: %v\n", err)
					}
				}
				if err := d.closeIssue(ctx, issueURL); err != nil {
					return fmt.Errorf("close report issue: %w", err)
				}
				fmt.Fprintf(d.logw, "Closed report issue: %s\n", issueURL)
				return nil
			}
		}

		if snap.allDone {
			if err := d.closeIssue(ctx, issueURL); err != nil {
				return fmt.Errorf("close report issue: %w", err)
			}
			return nil
		}

		if err := d.sleep(ctx, cfg.interval); err != nil {
			return err
		}
	}
}

func runGH(ctx context.Context, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg != "" {
			return "", fmt.Errorf("gh %s failed: %w: %s", strings.Join(args, " "), err, msg)
		}
		return "", fmt.Errorf("gh %s failed: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(out.String()), nil
}

func ensureLabel(ctx context.Context, repo, label string) error {
	if label == "" {
		return nil
	}
	_, err := runGH(ctx, "", "label", "create", label, "--repo", repo, "--color", "0E8A16", "--description", "Live nixpkgs-review report", "--force")
	return err
}

func fetchRunJobs(ctx context.Context, repo, runID string) ([]byte, error) {
	endpoint := fmt.Sprintf("repos/%s/actions/runs/%s/jobs", repo, runID)
	out, err := exec.CommandContext(ctx, "gh", "api", "-X", "GET", endpoint, "--paginate", "--slurp").Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return nil, fmt.Errorf("gh api failed: %w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return nil, fmt.Errorf("gh api failed: %w", err)
	}
	return out, nil
}

func runResumeCommand(ctx context.Context, resumeBin, runID string) (string, error) {
	cmd := exec.CommandContext(ctx, resumeBin, "-no-watch", "-all", runID)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(errBuf.String()))
	}
	return strings.TrimSpace(out.String()) + "\n", nil
}

func appendStepSummary(path, content string) error {
	if path == "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(content)
	return err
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
	flag.StringVar(&cfg.title, "title", "", "Report issue title")
	flag.StringVar(&cfg.label, "label", "review-report", "Label to apply to report issues")
	flag.StringVar(&cfg.serverURL, "server-url", "https://github.com", "GitHub server URL")
	flag.StringVar(&cfg.resumeBin, "resume-bin", "resume", "Path to resume binary")
	flag.BoolVar(&cfg.expectDarwinRelax, "expect-darwin-relaxed", false, "Wait until aarch64-darwin (sandbox=false) job appears")
	flag.DurationVar(&cfg.interval, "interval", 30*time.Second, "Polling interval")
	flag.IntVar(&cfg.maxErrors, "max-errors", 5, "Maximum consecutive API errors before failing")
	flag.Parse()

	if cfg.repo == "" || cfg.runID == "" {
		fmt.Fprintln(os.Stderr, "repo and run-id are required")
		os.Exit(2)
	}
	if cfg.title == "" {
		cfg.title = fmt.Sprintf("Report for run %s", cfg.runID)
	}
	if cfg.maxErrors < 1 {
		fmt.Fprintln(os.Stderr, "max-errors must be at least 1")
		os.Exit(2)
	}
	cfg.stepSummaryPath = os.Getenv("GITHUB_STEP_SUMMARY")

	ctx := context.Background()
	useLabel := cfg.label
	if err := ensureLabel(ctx, cfg.repo, useLabel); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to ensure label %q: %v\n", useLabel, err)
		useLabel = ""
	}

	d := deps{
		fetchJobs: func(ctx context.Context) ([]byte, error) {
			return fetchRunJobs(ctx, cfg.repo, cfg.runID)
		},
		runResume: func(ctx context.Context) (string, error) {
			return runResumeCommand(ctx, cfg.resumeBin, cfg.runID)
		},
		createIssue: func(ctx context.Context, body string) (string, error) {
			args := []string{"issue", "create", "--repo", cfg.repo, "--title", cfg.title, "--body-file", "-"}
			if useLabel != "" {
				args = append(args, "--label", useLabel)
			}
			return runGH(ctx, body, args...)
		},
		updateIssue: func(ctx context.Context, issueURL, body string) error {
			_, err := runGH(ctx, body, "issue", "edit", issueURL, "--body-file", "-")
			return err
		},
		closeIssue: func(ctx context.Context, issueURL string) error {
			_, err := runGH(ctx, "", "issue", "close", issueURL)
			return err
		},
		sleep: sleepWithContext,
		writeSummary: func(content string) error {
			return appendStepSummary(cfg.stepSummaryPath, content)
		},
		logw: os.Stdout,
	}

	if err := watchAndUpdate(ctx, cfg, d); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
