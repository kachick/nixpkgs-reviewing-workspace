package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kachick/nixpkgs-reviewing-workspace/internal/shellwords"
)

type execRunner interface {
	Run(ctx context.Context, name string, args ...string) error
}

type defaultRunner struct{}

func (defaultRunner) Run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func buildReviewArgs(prNumber string, runTests bool, extraArgs string) ([]string, error) {
	var args []string
	if prNumber != "" {
		args = append(args, "pr", prNumber, "--print-result")
		if runTests {
			args = append(args, "--tests")
		}
	}
	if extraArgs != "" {
		parsed, err := shellwords.Split(extraArgs)
		if err != nil {
			return nil, fmt.Errorf("parse extra args: %w", err)
		}
		args = append(args, parsed...)
	}
	if len(args) == 0 {
		return nil, errors.New("no nixpkgs-review arguments provided")
	}
	return args, nil
}

func runReview(ctx context.Context, prNumber string, runTests bool, extraArgs string, runner execRunner) error {
	args, err := buildReviewArgs(prNumber, runTests, extraArgs)
	if err != nil {
		return err
	}
	return runner.Run(ctx, "nixpkgs-review", args...)
}

func findReportFiles(cacheDir string) ([]string, error) {
	root := filepath.Join(cacheDir, "nixpkgs-review")
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	var reports []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && d.Name() == "report.md" {
			reports = append(reports, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(reports)
	return reports, nil
}

const darwinHeader = "### `aarch64-darwin`"

func annotateDarwinContent(content, sandbox string) string {
	replacement := fmt.Sprintf("%s (sandbox=%s)", darwinHeader, sandbox)
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, darwinHeader) && !strings.HasPrefix(line, darwinHeader+" (sandbox=") {
			lines[i] = replacement + strings.TrimPrefix(line, darwinHeader)
		}
	}
	return strings.Join(lines, "\n")
}

func annotateDarwinReports(cacheDir, sandbox string) error {
	if sandbox != "true" && sandbox != "false" {
		return fmt.Errorf("sandbox must be \"true\" or \"false\", got %q", sandbox)
	}

	reports, err := findReportFiles(cacheDir)
	if err != nil {
		return err
	}
	for _, reportPath := range reports {
		info, err := os.Stat(reportPath)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(reportPath)
		if err != nil {
			return err
		}
		updated := annotateDarwinContent(string(raw), sandbox)
		if updated != string(raw) {
			if err := os.WriteFile(reportPath, []byte(updated), info.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeStepSummary(cacheDir, summaryPath string) error {
	if summaryPath == "" {
		return errors.New("summary file path must not be empty")
	}

	reports, err := findReportFiles(cacheDir)
	if err != nil {
		return err
	}
	if len(reports) == 0 {
		return nil
	}

	f, err := os.OpenFile(summaryPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	for _, reportPath := range reports {
		raw, err := os.ReadFile(reportPath)
		if err != nil {
			return err
		}
		if _, err := f.Write(raw); err != nil {
			return err
		}
	}
	return nil
}

// Disallowed characters in actions/upload-artifact: ", :, <, >, |, *, ?, \r, \n, \
func hasDisallowedArtifactChar(name string) bool {
	return strings.ContainsAny(name, `":*?<>|\`+"\r\n")
}

func sanitizeEntryName(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '"', ':', '*', '?', '<', '>', '|', '\\', '\r', '\n':
			return '_'
		default:
			return r
		}
	}, name)
}

func treeHasDisallowedName(dir string, visited map[string]bool) (bool, error) {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false, err
	}
	if visited[realDir] {
		return false, nil
	}
	visited[realDir] = true

	entries, err := os.ReadDir(realDir)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if hasDisallowedArtifactChar(entry.Name()) {
			return true, nil
		}
		fullPath := filepath.Join(realDir, entry.Name())
		info, err := os.Stat(fullPath)
		if err != nil {
			// Skip broken symlinks inside Nix store results.
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return false, err
		}
		if info.IsDir() {
			found, err := treeHasDisallowedName(fullPath, visited)
			if err != nil {
				return false, err
			}
			if found {
				return true, nil
			}
		}
	}
	return false, nil
}

func archiveDirTarGz(srcDir, dstPath string) (retErr error) {
	realRoot, err := filepath.EvalSymlinks(srcDir)
	if err != nil {
		return err
	}

	outFile, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := outFile.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
		if retErr != nil {
			_ = os.Remove(dstPath)
		}
	}()

	gw := gzip.NewWriter(outFile)
	defer func() {
		if cerr := gw.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
	}()

	tw := tar.NewWriter(gw)
	defer func() {
		if cerr := tw.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
	}()

	return filepath.WalkDir(realRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(realRoot, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}

		info, err := os.Lstat(path)
		if err != nil {
			return err
		}

		var linkTarget string
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err = os.Readlink(path)
			if err != nil {
				return err
			}
		}

		hdr, err := tar.FileInfoHeader(info, linkTarget)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)

		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(tw, f)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
		return nil
	})
}

func sanitizeCache(cacheDir string, logw io.Writer) error {
	targetDir := filepath.Join(cacheDir, "nixpkgs-review")
	info, err := os.Stat(targetDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return nil
	}

	// 1. Archive symlinks pointing to directories containing disallowed characters.
	var symlinks []string
	err = filepath.WalkDir(targetDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			symlinks = append(symlinks, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	slices.Sort(symlinks)

	for _, symlink := range symlinks {
		stat, err := os.Stat(symlink)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if !stat.IsDir() {
			continue
		}

		bad, err := treeHasDisallowedName(symlink, make(map[string]bool))
		if err != nil {
			return err
		}
		if !bad {
			continue
		}

		fmt.Fprintf(logw, "Archiving problematic symlink: %s\n", symlink)
		if err := archiveDirTarGz(symlink, symlink+".tar.gz"); err != nil {
			return fmt.Errorf("archive %s: %w", symlink, err)
		}
		if err := os.Remove(symlink); err != nil {
			return fmt.Errorf("remove symlink %s: %w", symlink, err)
		}
	}

	// 2. Sanitize regular files or directories directly containing disallowed characters (deepest first).
	var entries []string
	err = filepath.WalkDir(targetDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != targetDir {
			entries = append(entries, path)
		}
		return nil
	})
	if err != nil {
		return err
	}

	slices.SortFunc(entries, func(a, b string) int {
		depthA := strings.Count(a, string(os.PathSeparator))
		depthB := strings.Count(b, string(os.PathSeparator))
		if depthA != depthB {
			return depthB - depthA
		}
		return strings.Compare(a, b)
	})

	for _, entry := range entries {
		base := filepath.Base(entry)
		if !hasDisallowedArtifactChar(base) {
			continue
		}
		sanitized := sanitizeEntryName(base)
		dst := filepath.Join(filepath.Dir(entry), sanitized)
		fmt.Fprintf(logw, "Renaming %s to %s\n", entry, dst)
		if err := os.Rename(entry, dst); err != nil {
			return fmt.Errorf("rename %s to %s: %w", entry, dst, err)
		}
	}

	return nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: review-helper <run|annotate-darwin|record-trees|write-summary|sanitize-cache> [flags]")
		os.Exit(2)
	}

	subcmd := os.Args[1]
	args := os.Args[2:]

	switch subcmd {
	case "run":
		fs := flag.NewFlagSet("run", flag.ExitOnError)
		prNumber := fs.String("pr-number", "", "Nixpkgs PR number")
		runTests := fs.Bool("run-tests", false, "Pass --tests to nixpkgs-review")
		reviewArgs := fs.String("args", "", "Extra nixpkgs-review args")
		_ = fs.Parse(args)

		if err := runReview(context.Background(), *prNumber, *runTests, *reviewArgs, defaultRunner{}); err != nil {
			if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
				os.Exit(exitErr.ExitCode())
			}
			fmt.Fprintf(os.Stderr, "review-helper run: %v\n", err)
			os.Exit(1)
		}

	case "annotate-darwin":
		fs := flag.NewFlagSet("annotate-darwin", flag.ExitOnError)
		cacheDir := fs.String("cache-dir", "", "XDG cache directory")
		sandbox := fs.String("sandbox", "", "Sandbox setting (true or false)")
		_ = fs.Parse(args)

		if *cacheDir == "" {
			fmt.Fprintln(os.Stderr, "review-helper annotate-darwin: -cache-dir is required")
			os.Exit(2)
		}
		if err := annotateDarwinReports(*cacheDir, *sandbox); err != nil {
			fmt.Fprintf(os.Stderr, "review-helper annotate-darwin: %v\n", err)
			os.Exit(1)
		}

	case "record-trees":
		fs := flag.NewFlagSet("record-trees", flag.ExitOnError)
		cacheDir := fs.String("cache-dir", "", "XDG cache directory")
		platform := fs.String("platform", "", "Platform label for this job")
		maxLines := fs.Int("max-lines", defaultMaxTreeLines, "Maximum tree entries per package")
		_ = fs.Parse(args)

		if *cacheDir == "" || *platform == "" {
			fmt.Fprintln(os.Stderr, "review-helper record-trees: -cache-dir and -platform are required")
			os.Exit(2)
		}
		if err := recordPackageTrees(context.Background(), *cacheDir, *platform, *maxLines, queryNixRequisites); err != nil {
			fmt.Fprintf(os.Stderr, "review-helper record-trees: %v\n", err)
			os.Exit(1)
		}

	case "write-summary":
		fs := flag.NewFlagSet("write-summary", flag.ExitOnError)
		cacheDir := fs.String("cache-dir", "", "XDG cache directory")
		summaryFile := fs.String("summary-file", os.Getenv("GITHUB_STEP_SUMMARY"), "Path to GITHUB_STEP_SUMMARY")
		_ = fs.Parse(args)

		if *cacheDir == "" {
			fmt.Fprintln(os.Stderr, "review-helper write-summary: -cache-dir is required")
			os.Exit(2)
		}
		if err := writeStepSummary(*cacheDir, *summaryFile); err != nil {
			fmt.Fprintf(os.Stderr, "review-helper write-summary: %v\n", err)
			os.Exit(1)
		}

	case "sanitize-cache":
		fs := flag.NewFlagSet("sanitize-cache", flag.ExitOnError)
		cacheDir := fs.String("cache-dir", "", "XDG cache directory")
		_ = fs.Parse(args)

		if *cacheDir == "" {
			fmt.Fprintln(os.Stderr, "review-helper sanitize-cache: -cache-dir is required")
			os.Exit(2)
		}
		if err := sanitizeCache(*cacheDir, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "review-helper sanitize-cache: %v\n", err)
			os.Exit(1)
		}

	default:
		fmt.Fprintf(os.Stderr, "review-helper: unknown subcommand %q\n", subcmd)
		os.Exit(2)
	}
}
