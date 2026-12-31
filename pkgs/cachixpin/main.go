package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kachick/nixpkgs-reviewing-workspace/internal/nixexpr"
	"github.com/kachick/nixpkgs-reviewing-workspace/internal/reviewmeta"
)

const defaultMaxBytes int64 = 2 * 1024 * 1024 * 1024 // 2 GiB

type commandRunner interface {
	RunCapture(ctx context.Context, name string, args ...string) (stdout, stderr []byte, err error)
	RunInteractive(ctx context.Context, name string, args ...string) error
}

type defaultRunner struct{}

func (defaultRunner) RunCapture(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func (defaultRunner) RunInteractive(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func buildFlakeLinkFarmExpr(repoRoot, pinName string) string {
	cleanPath := filepath.Clean(repoRoot)
	return fmt.Sprintf(`let
  f = builtins.getFlake (toString %s);
  system = builtins.currentSystem;
  pkgs = f.inputs.nixpkgs.legacyPackages.${system};
in
  pkgs.linkFarm %s (map (name: { inherit name; path = f.packages.${system}.${name}; }) (builtins.attrNames f.packages.${system}))`,
		nixexpr.QuoteString(cleanPath),
		nixexpr.QuoteString(pinName),
	)
}

func buildEntriesLinkFarmExpr(flakeDir, pinName string, entries []reviewmeta.StoreEntry) string {
	var items strings.Builder
	for _, entry := range entries {
		fmt.Fprintf(&items, "    { name = %s; path = builtins.storePath %s; }\n",
			nixexpr.QuoteString(entry.Name),
			nixexpr.QuoteString(entry.StorePath),
		)
	}
	return fmt.Sprintf(`let
  f = builtins.getFlake (toString %s);
  system = builtins.currentSystem;
  pkgs = f.inputs.nixpkgs.legacyPackages.${system};
in
  pkgs.linkFarm %s [
%s  ]`,
		nixexpr.QuoteString(filepath.Clean(flakeDir)),
		nixexpr.QuoteString(pinName),
		items.String(),
	)
}

func buildNixExpr(ctx context.Context, runner commandRunner, expr string) (string, error) {
	stdout, stderr, err := runner.RunCapture(ctx, "nix", "build", "--impure", "--no-link", "--print-out-paths", "--expr", expr)
	if err != nil {
		errOut := strings.TrimSpace(string(stderr))
		if errOut == "" {
			errOut = strings.TrimSpace(string(stdout))
		}
		return "", fmt.Errorf("nix build failed: %w (output: %s)", err, errOut)
	}

	lines := bytes.Split(bytes.TrimSpace(stdout), []byte("\n"))
	if len(lines) == 0 || len(lines[len(lines)-1]) == 0 {
		return "", errors.New("nix build produced an empty store path")
	}
	storePath := strings.TrimSpace(string(lines[len(lines)-1]))
	if !strings.HasPrefix(storePath, "/nix/store/") {
		return "", fmt.Errorf("nix build produced an invalid store path: %q", storePath)
	}
	return storePath, nil
}

func parsePathInfoSizes(output []byte) (int64, error) {
	var total int64
	for line := range strings.SplitSeq(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		size, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("parse size from %q: %w", line, err)
		}
		total += size
	}
	return total, nil
}

func computeTotalNARSize(ctx context.Context, runner commandRunner, storePaths []string) (int64, error) {
	args := append([]string{"path-info", "--size"}, storePaths...)
	stdout, stderr, err := runner.RunCapture(ctx, "nix", args...)
	if err != nil {
		return 0, fmt.Errorf("nix path-info failed: %w (%s)", err, strings.TrimSpace(string(stderr)))
	}
	return parsePathInfoSizes(stdout)
}

func reviewPinName(prNumber, reviewArgs string) (string, bool) {
	if prNumber != "" {
		return "review-nixpkgs-" + prNumber, true
	}
	if reviewArgs != "" {
		sum := sha256.Sum256([]byte(reviewArgs))
		return "review-nixpkgs-" + hex.EncodeToString(sum[:])[:12], true
	}
	return "", false
}

func sanitizePinRef(ref string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '\r', '\n', ' ':
			return '-'
		default:
			return r
		}
	}, ref)
}

func pushAndPinEntries(
	ctx context.Context,
	runner commandRunner,
	cache, pinName, flakeDir string,
	keepDays int,
	maxBytes int64,
	entries []reviewmeta.StoreEntry,
	uniquePaths []string,
	logw io.Writer,
) (reviewmeta.CachixPushMeta, error) {
	meta := reviewmeta.CachixPushMeta{
		Cache: cache,
		Pin:   pinName,
	}

	totalBytes, err := computeTotalNARSize(ctx, runner, uniquePaths)
	if err != nil {
		return meta, err
	}
	if totalBytes > maxBytes {
		reason := fmt.Sprintf("total package size (%d bytes) exceeds %d byte limit", totalBytes, maxBytes)
		fmt.Fprintf(logw, "::warning::Skipping Cachix push: %s\n", reason)
		meta.SkippedReason = reason
		return meta, nil
	}

	absFlake, err := filepath.Abs(flakeDir)
	if err != nil {
		return meta, fmt.Errorf("resolve flake dir: %w", err)
	}
	expr := buildEntriesLinkFarmExpr(absFlake, pinName, entries)
	linkFarmPath, err := buildNixExpr(ctx, runner, expr)
	if err != nil {
		return meta, err
	}

	pushArgs := append([]string{"push", cache, linkFarmPath}, uniquePaths...)
	if err := runner.RunInteractive(ctx, "cachix", pushArgs...); err != nil {
		return meta, fmt.Errorf("cachix push failed: %w", err)
	}
	if err := runner.RunInteractive(ctx, "cachix", "pin", cache, pinName, linkFarmPath, "--keep-days", strconv.Itoa(keepDays)); err != nil {
		return meta, fmt.Errorf("cachix pin failed: %w", err)
	}

	meta.LinkFarm = linkFarmPath
	meta.Packages = entries
	return meta, nil
}

type flakeOptions struct {
	cache         string
	pin           string
	keepRevisions int
	repoRoot      string
}

func runFlake(ctx context.Context, opts flakeOptions, runner commandRunner, logw io.Writer) error {
	if strings.TrimSpace(opts.cache) == "" {
		return errors.New("cache must not be empty")
	}
	if strings.TrimSpace(opts.pin) == "" {
		return errors.New("pin must not be empty")
	}
	if opts.keepRevisions <= 0 {
		return errors.New("keep-revisions must be greater than zero")
	}

	absRoot, err := filepath.Abs(opts.repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repository root: %w", err)
	}

	expr := buildFlakeLinkFarmExpr(absRoot, opts.pin)
	storePath, err := buildNixExpr(ctx, runner, expr)
	if err != nil {
		return err
	}
	fmt.Fprintf(logw, "Built store path: %s\n", storePath)

	if err := runner.RunInteractive(ctx, "cachix", "push", opts.cache, storePath); err != nil {
		return fmt.Errorf("cachix push failed: %w", err)
	}
	if err := runner.RunInteractive(ctx, "cachix", "pin", opts.cache, opts.pin, storePath, "--keep-revisions", strconv.Itoa(opts.keepRevisions)); err != nil {
		return fmt.Errorf("cachix pin failed: %w", err)
	}
	return nil
}

type reviewOptions struct {
	cache      string
	cacheDir   string
	flakeDir   string
	prNumber   string
	reviewArgs string
	keepDays   int
	maxBytes   int64
	authToken  string
}

func runReviewPush(ctx context.Context, opts reviewOptions, runner commandRunner, logw io.Writer) error {
	if opts.authToken == "" {
		fmt.Fprintln(logw, "CACHIX_AUTH_TOKEN is not set; skipping Cachix push")
		return nil
	}

	resultsDir, err := reviewmeta.FindFirstResultsDir(opts.cacheDir)
	if err != nil {
		return err
	}
	if resultsDir == "" {
		fmt.Fprintln(logw, "No results directory found; skipping Cachix push")
		return nil
	}

	entries, uniquePaths, err := reviewmeta.ResolveRootEntries(ctx, resultsDir, func(ctx context.Context, target string) ([]string, error) {
		stdout, stderr, err := runner.RunCapture(ctx, "nix-store", "-q", "--requisites", target)
		if err != nil {
			return nil, fmt.Errorf("nix-store --requisites %s failed: %w (%s)", target, err, strings.TrimSpace(string(stderr)))
		}
		return strings.Fields(string(stdout)), nil
	})
	if err != nil {
		return err
	}
	if len(uniquePaths) == 0 {
		fmt.Fprintf(logw, "No built packages found in %s; skipping Cachix push\n", resultsDir)
		return nil
	}

	pinName, ok := reviewPinName(opts.prNumber, opts.reviewArgs)
	if !ok {
		fmt.Fprintln(logw, "::warning::Neither PR_NUMBER nor REVIEW_ARGS is provided. Skipping Cachix pin.")
		return nil
	}

	meta, err := pushAndPinEntries(ctx, runner, opts.cache, pinName, opts.flakeDir, opts.keepDays, opts.maxBytes, entries, uniquePaths, logw)
	if err != nil {
		return err
	}
	metaPath := filepath.Join(opts.cacheDir, "nixpkgs-review", reviewmeta.CachixMetaFileName)
	if err := reviewmeta.WriteJSON(metaPath, &meta); err != nil {
		return fmt.Errorf("write cachix metadata: %w", err)
	}
	return nil
}

type buildOptions struct {
	cache       string
	workDir     string
	flakeDir    string
	packageName string
	ref         string
	keepDays    int
	maxBytes    int64
	authToken   string
}

func runBuildPush(ctx context.Context, opts buildOptions, runner commandRunner, logw io.Writer) error {
	if opts.authToken == "" {
		fmt.Fprintln(logw, "CACHIX_AUTH_TOKEN is not set; skipping Cachix push")
		return nil
	}

	matches, err := filepath.Glob(filepath.Join(opts.workDir, "result*"))
	if err != nil {
		return err
	}
	entries, uniquePaths, err := reviewmeta.CollectEntriesFromPaths(matches)
	if err != nil {
		return err
	}
	if len(uniquePaths) == 0 {
		fmt.Fprintln(logw, "No built packages found; skipping Cachix push")
		return nil
	}

	pinName := fmt.Sprintf("build-%s-%s", opts.packageName, sanitizePinRef(opts.ref))
	_, err = pushAndPinEntries(ctx, runner, opts.cache, pinName, opts.flakeDir, opts.keepDays, opts.maxBytes, entries, uniquePaths, logw)
	return err
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: cachixpin <flake|review|build> [flags]")
		os.Exit(2)
	}

	subcmd := os.Args[1]
	args := os.Args[2:]
	ctx := context.Background()

	switch subcmd {
	case "flake":
		fs := flag.NewFlagSet("flake", flag.ExitOnError)
		var opts flakeOptions
		fs.StringVar(&opts.cache, "cache", "kachick", "Target Cachix cache name")
		fs.StringVar(&opts.pin, "pin", "nixpkgs-reviewing-workspace", "Cachix pin name")
		fs.IntVar(&opts.keepRevisions, "keep-revisions", 10, "Number of revisions to keep")
		fs.StringVar(&opts.repoRoot, "repo-root", ".", "Path to the flake repository root")
		_ = fs.Parse(args)

		if err := runFlake(ctx, opts, defaultRunner{}, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "cachixpin flake: %v\n", err)
			os.Exit(1)
		}

	case "review":
		fs := flag.NewFlagSet("review", flag.ExitOnError)
		var opts reviewOptions
		fs.StringVar(&opts.cache, "cache", "kachick", "Target Cachix cache name")
		fs.StringVar(&opts.cacheDir, "cache-dir", "", "XDG cache directory")
		fs.StringVar(&opts.flakeDir, "flake-dir", "", "Path to this repository flake directory")
		fs.StringVar(&opts.prNumber, "pr-number", "", "Nixpkgs PR number")
		fs.StringVar(&opts.reviewArgs, "args", "", "Extra nixpkgs-review args")
		fs.IntVar(&opts.keepDays, "keep-days", 21, "Number of days to keep the pin")
		fs.Int64Var(&opts.maxBytes, "max-bytes", defaultMaxBytes, "Maximum total NAR size in bytes")
		_ = fs.Parse(args)
		opts.authToken = os.Getenv("CACHIX_AUTH_TOKEN")

		if opts.cacheDir == "" || opts.flakeDir == "" {
			fmt.Fprintln(os.Stderr, "cachixpin review: -cache-dir and -flake-dir are required")
			os.Exit(2)
		}
		if err := runReviewPush(ctx, opts, defaultRunner{}, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "cachixpin review: %v\n", err)
			os.Exit(1)
		}

	case "build":
		fs := flag.NewFlagSet("build", flag.ExitOnError)
		var opts buildOptions
		fs.StringVar(&opts.cache, "cache", "kachick", "Target Cachix cache name")
		fs.StringVar(&opts.workDir, "work-dir", ".", "Directory containing ./result* symlinks")
		fs.StringVar(&opts.flakeDir, "flake-dir", "", "Path to this repository flake directory")
		fs.StringVar(&opts.packageName, "package-name", "", "Built package attribute name")
		fs.StringVar(&opts.ref, "ref", "", "Built git ref")
		fs.IntVar(&opts.keepDays, "keep-days", 21, "Number of days to keep the pin")
		fs.Int64Var(&opts.maxBytes, "max-bytes", defaultMaxBytes, "Maximum total NAR size in bytes")
		_ = fs.Parse(args)
		opts.authToken = os.Getenv("CACHIX_AUTH_TOKEN")

		if opts.flakeDir == "" || opts.packageName == "" || opts.ref == "" {
			fmt.Fprintln(os.Stderr, "cachixpin build: -flake-dir, -package-name, and -ref are required")
			os.Exit(2)
		}
		if err := runBuildPush(ctx, opts, defaultRunner{}, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "cachixpin build: %v\n", err)
			os.Exit(1)
		}

	default:
		fmt.Fprintf(os.Stderr, "cachixpin: unknown subcommand %q\n", subcmd)
		os.Exit(2)
	}
}
