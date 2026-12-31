package main

import (
	"encoding/json/v2"
	"os/exec"
	"strings"

	"github.com/kachick/nixpkgs-reviewing-workspace/internal/reviewmeta"
)

type runJob struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"url"`
}

// isAuxiliaryJob returns true for orchestration/reporting jobs that do not produce review reports.
func isAuxiliaryJob(name string) bool {
	return name == "setup" || strings.HasPrefix(name, "wait-") || strings.HasPrefix(name, "report")
}

// parseIncompleteJobs returns finished jobs that did not succeed, and non-auxiliary jobs still running or queued.
func parseIncompleteJobs(data []byte) (failed []runJob, pending []runJob, err error) {
	var run struct {
		Jobs []runJob `json:"jobs"`
	}
	if err := json.Unmarshal(data, &run); err != nil {
		return nil, nil, err
	}

	for _, job := range run.Jobs {
		if job.Status != "completed" {
			if !isAuxiliaryJob(job.Name) {
				pending = append(pending, job)
			}
			continue
		}
		switch job.Conclusion {
		case "success", "skipped":
			continue
		}
		failed = append(failed, job)
	}
	return failed, pending, nil
}

func fetchIncompleteJobs(runID string) (failed []runJob, pending []runJob, err error) {
	out, err := exec.Command("gh", "run", "view", runID, "--json", "jobs").Output()
	if err != nil {
		return nil, nil, err
	}
	return parseIncompleteJobs(out)
}

func toJobStatuses(jobs []runJob) []reviewmeta.JobStatus {
	out := make([]reviewmeta.JobStatus, 0, len(jobs))
	for _, job := range jobs {
		out = append(out, reviewmeta.JobStatus{
			Name:       job.Name,
			URL:        job.URL,
			Status:     job.Status,
			Conclusion: job.Conclusion,
		})
	}
	return out
}

func appendIncompleteJobs(report string, failed, pending []runJob) string {
	return reviewmeta.AppendWorkspaceSection(
		report,
		reviewmeta.FormatIncompleteJobsSection(toJobStatuses(failed), toJobStatuses(pending)),
	)
}
