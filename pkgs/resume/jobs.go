package main

import (
	"encoding/json/v2"
	"fmt"
	"os/exec"
	"strings"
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

func appendIncompleteJobs(report string, failed, pending []runJob) string {
	if len(failed) == 0 && len(pending) == 0 {
		return report
	}

	var builder strings.Builder
	builder.WriteString(strings.TrimRight(report, "\n"))
	builder.WriteByte('\n')
	if len(failed) > 0 {
		builder.WriteString("\nMissing results from these jobs:\n\n")
		for _, job := range failed {
			fmt.Fprintf(&builder, "- [%s](%s): %s\n", job.Name, job.URL, job.Conclusion)
		}
	}
	if len(pending) > 0 {
		builder.WriteString("\nStill running or queued:\n\n")
		for _, job := range pending {
			fmt.Fprintf(&builder, "- [%s](%s): %s\n", job.Name, job.URL, job.Status)
		}
	}
	return builder.String()
}
