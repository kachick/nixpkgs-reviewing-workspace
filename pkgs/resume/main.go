package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func assetNameFor(arch, osName string) string {
	switch arch + "/" + osName {
	case "amd64/linux":
		return "X64-Linux"
	case "arm64/linux":
		return "ARM64-Linux"
	case "arm64/darwin":
		return "ARM64-macOS"
	default:
		return ""
	}
}

func getCurrentAssetName() string {
	return assetNameFor(runtime.GOARCH, runtime.GOOS)
}

func determineDownloadArgs(runID, tempDir, currentAssetName string, all bool) ([]string, bool) {
	if all {
		return []string{"run", "download", runID, "--dir", tempDir}, false
	}

	if currentAssetName != "" {
		return []string{"run", "download", runID, "--dir", tempDir, "--pattern", "*" + currentAssetName + "*"}, false
	}

	return []string{"run", "download", runID, "--dir", tempDir}, true
}

const (
	defaultServerURL  = "https://github.com"
	defaultRepository = "kachick/nixpkgs-reviewing-workspace"
)

func buildRunURL(serverURL, repository, runID string) string {
	if serverURL == "" {
		serverURL = defaultServerURL
	}
	if repository == "" {
		repository = defaultRepository
	}
	return fmt.Sprintf("%s/%s/actions/runs/%s", serverURL, repository, runID)
}

const reviewVersionFileName = "nixpkgs-review-version.txt"

func findReviewVersion(dir string) (string, error) {
	var version string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && filepath.Base(path) == reviewVersionFileName {
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			v := strings.TrimSpace(string(content))
			if v != "" && version == "" {
				version = v
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return version, nil
}

func appendFooter(report, runURL, version string) string {
	trimmed := strings.TrimRight(report, "\n")
	if version != "" {
		return fmt.Sprintf("%s\n\n---\n\n[Built in this run](%s) (%s)\n", trimmed, runURL, version)
	}
	return fmt.Sprintf("%s\n\n---\n\n[Built in this run](%s)\n", trimmed, runURL)
}

func main() {
	var allArtifacts bool
	var noWatch bool
	flag.BoolVar(&allArtifacts, "all", false, "download all architecture artifacts")
	flag.BoolVar(&noWatch, "no-watch", false, "skip waiting for the run to complete and report available artifacts")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s [flags] <run_id>\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()

	args := flag.Args()
	if len(args) < 1 {
		flag.Usage()
		os.Exit(1)
	}
	runID := args[0]

	// Check the value for clarity and robustness.
	// Some other tools check only for existence, so don't define it in .envrc even as "false".
	// For example, Gemini CLI UI degraded when CI=false was set.
	inRunner := os.Getenv("GITHUB_ACTIONS") == "true"
	currentAssetName := getCurrentAssetName()

	if !inRunner && !noWatch {
		cmd := exec.Command("gh", "run", "watch", runID, "--interval", "10")
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		_ = cmd.Run()
	}

	tempDir, err := os.MkdirTemp("", "nixpkgs-reviewing-workspace.run-"+runID+".*")
	if err != nil {
		log.Fatalf("Failed to create temp dir: %v", err)
	}

	downloadArgs, isUnknownArch := determineDownloadArgs(runID, tempDir, currentAssetName, allArtifacts || inRunner)
	if isUnknownArch {
		fmt.Fprintf(os.Stderr, "Warning: unknown host architecture/OS (%s/%s). Falling back to downloading all artifacts.\n", runtime.GOARCH, runtime.GOOS)
	}

	fmt.Fprintf(os.Stderr, "Downloading artifacts to %s...\n", tempDir)
	downloadCmd := exec.Command("gh", downloadArgs...)
	downloadCmd.Stderr = os.Stderr
	if err := downloadCmd.Run(); err != nil {
		log.Fatalf("Failed to download artifacts: %v", err)
	}

	fmt.Fprintln(os.Stderr, "Downloaded files:")
	err = filepath.WalkDir(tempDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			absPath, err := filepath.Abs(path)
			if err != nil {
				absPath = path
			}

			displayPath := absPath
			if currentAssetName != "" && extractAssetName(absPath) == currentAssetName {
				displayPath = "\x1b[32m" + absPath + "\x1b[0m"
			}
			fmt.Fprintf(os.Stderr, "  %s\n", displayPath)
		}
		return nil
	})
	if err != nil {
		log.Printf("Error listing files: %v", err)
	}

	var reports []string
	err = filepath.WalkDir(tempDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && filepath.Base(path) == "report.md" {
			reports = append(reports, path)
		}
		return nil
	})
	if err != nil {
		log.Fatalf("Failed to find reports: %v", err)
	}

	if len(reports) == 0 {
		log.Fatalf("No report.md found in %s", tempDir)
	}

	SortPaths(reports)

	finalReport, err := ConcatReports(reports)
	if err != nil {
		log.Fatalf("Failed to concatenate reports: %v", err)
	}

	runURL := buildRunURL(os.Getenv("GITHUB_SERVER_URL"), os.Getenv("GITHUB_REPOSITORY"), runID)
	reviewVersion, err := findReviewVersion(tempDir)
	if err != nil {
		log.Printf("Warning: failed to read review version: %v", err)
	}
	finalReport = appendFooter(finalReport, runURL, reviewVersion)

	// Only warn on errors because workspace notes are hints. Failing here would drop the reports already collected.
	failedJobs, pendingJobs, err := fetchIncompleteJobs(runID)
	if err != nil {
		log.Printf("Warning: failed to list incomplete jobs: %v", err)
	}
	cachixMetas, err := findCachixMeta(tempDir)
	if err != nil {
		log.Printf("Warning: failed to read Cachix metadata: %v", err)
	}
	platformTrees, err := findPlatformTrees(tempDir)
	if err != nil {
		log.Printf("Warning: failed to read package trees: %v", err)
	}
	finalReport = appendWorkspaceInfo(finalReport, failedJobs, pendingJobs, cachixMetas, platformTrees)

	checker := &BetterleaksChecker{}
	if err := checker.Check(context.Background(), finalReport); err != nil {
		log.Fatalf("Secret leak check failed for combined report: %v", err)
	}

	fmt.Println()
	fmt.Println(finalReport)

	if isUnknownArch {
		fmt.Fprintf(os.Stderr, "Error: host architecture/OS (%s/%s) is unrecognized; downloaded all artifacts as fallback.\n", runtime.GOARCH, runtime.GOOS)
		os.Exit(1)
	}
}
