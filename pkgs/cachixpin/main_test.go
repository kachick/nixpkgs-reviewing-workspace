package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kachick/nixpkgs-reviewing-workspace/internal/reviewmeta"
)

type fakeRunner struct {
	captureFunc     func(name string, args ...string) ([]byte, []byte, error)
	interactiveLogs []string
}

func (f *fakeRunner) RunCapture(_ context.Context, name string, args ...string) ([]byte, []byte, error) {
	if f.captureFunc != nil {
		return f.captureFunc(name, args...)
	}
	return nil, nil, fmt.Errorf("unexpected capture call: %s %v", name, args)
}

func (f *fakeRunner) RunInteractive(_ context.Context, name string, args ...string) error {
	f.interactiveLogs = append(f.interactiveLogs, name+" "+strings.Join(args, " "))
	return nil
}

func TestParsePathInfoSizes(t *testing.T) {
	got, err := parsePathInfoSizes([]byte("/nix/store/a 1024\n/nix/store/b 2048\n"))
	if err != nil {
		t.Fatalf("parsePathInfoSizes() error = %v", err)
	}
	if got != 3072 {
		t.Errorf("got = %d, want 3072", got)
	}
}

func TestReviewPinName(t *testing.T) {
	pin, ok := reviewPinName("42", "-p foo")
	if !ok || pin != "review-nixpkgs-42" {
		t.Errorf("reviewPinName(pr) = (%q, %v), want (review-nixpkgs-42, true)", pin, ok)
	}

	pin, ok = reviewPinName("", "rev HEAD -p hello")
	if !ok || !strings.HasPrefix(pin, "review-nixpkgs-") || len(pin) != len("review-nixpkgs-")+12 {
		t.Errorf("reviewPinName(args) = (%q, %v), want 12-char hash suffix", pin, ok)
	}

	if _, ok := reviewPinName("", ""); ok {
		t.Error("expected ok=false when both pr and args are empty")
	}
}

func TestRunFlake(t *testing.T) {
	runner := &fakeRunner{
		captureFunc: func(name string, args ...string) ([]byte, []byte, error) {
			if name == "nix" && len(args) > 0 && args[0] == "build" {
				return []byte("/nix/store/0000-nixpkgs-reviewing-workspace\n"), nil, nil
			}
			return nil, nil, fmt.Errorf("unexpected call: %s %v", name, args)
		},
	}

	var logs bytes.Buffer
	err := runFlake(context.Background(), flakeOptions{
		cache:         "kachick",
		pin:           "nixpkgs-reviewing-workspace",
		keepRevisions: 10,
		repoRoot:      t.TempDir(),
	}, runner, &logs)
	if err != nil {
		t.Fatalf("runFlake() error = %v", err)
	}

	wantCalls := []string{
		"cachix push kachick /nix/store/0000-nixpkgs-reviewing-workspace",
		"cachix pin kachick nixpkgs-reviewing-workspace /nix/store/0000-nixpkgs-reviewing-workspace --keep-revisions 10",
	}
	if !slices.Equal(runner.interactiveLogs, wantCalls) {
		t.Errorf("interactiveLogs = %v, want %v", runner.interactiveLogs, wantCalls)
	}
}

func TestRunReviewPushFiltersDownstreamAndPins(t *testing.T) {
	base := t.TempDir()
	cacheDir := filepath.Join(base, "cache")
	resultsDir := filepath.Join(cacheDir, "nixpkgs-review", "pr-100", "results")
	if err := os.MkdirAll(resultsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	rootTarget := filepath.Join(base, "root-pkg")
	downstreamTarget := filepath.Join(base, "downstream-pkg")
	if err := os.MkdirAll(rootTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downstreamTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rootTarget, filepath.Join(resultsDir, "root")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(downstreamTarget, filepath.Join(resultsDir, "downstream")); err != nil {
		t.Fatal(err)
	}

	realRoot, err := filepath.EvalSymlinks(rootTarget)
	if err != nil {
		t.Fatal(err)
	}
	realDownstream, err := filepath.EvalSymlinks(downstreamTarget)
	if err != nil {
		t.Fatal(err)
	}

	runner := &fakeRunner{
		captureFunc: func(name string, args ...string) ([]byte, []byte, error) {
			switch name {
			case "nix-store":
				target := args[len(args)-1]
				if target == realDownstream {
					return []byte(realRoot + "\n" + realDownstream + "\n"), nil, nil
				}
				return []byte(realRoot + "\n"), nil, nil
			case "nix":
				switch args[0] {
				case "path-info":
					return []byte(realRoot + " 512\n"), nil, nil
				case "build":
					return []byte("/nix/store/1111-review-nixpkgs-100\n"), nil, nil
				}
			}
			return nil, nil, fmt.Errorf("unexpected call: %s %v", name, args)
		},
	}

	var logs bytes.Buffer
	err = runReviewPush(context.Background(), reviewOptions{
		cache:     "kachick",
		cacheDir:  cacheDir,
		flakeDir:  base,
		prNumber:  "100",
		keepDays:  21,
		maxBytes:  defaultMaxBytes,
		authToken: "dummy-token",
	}, runner, &logs)
	if err != nil {
		t.Fatalf("runReviewPush() error = %v", err)
	}

	wantCalls := []string{
		"cachix push kachick /nix/store/1111-review-nixpkgs-100 " + realRoot,
		"cachix pin kachick review-nixpkgs-100 /nix/store/1111-review-nixpkgs-100 --keep-days 21",
	}
	if !slices.Equal(runner.interactiveLogs, wantCalls) {
		t.Errorf("interactiveLogs = %v, want %v", runner.interactiveLogs, wantCalls)
	}

	metaPath := filepath.Join(cacheDir, "nixpkgs-review", reviewmeta.CachixMetaFileName)
	meta, err := reviewmeta.ReadJSON[reviewmeta.CachixPushMeta](metaPath)
	if err != nil {
		t.Fatalf("ReadJSON(%s) error = %v", metaPath, err)
	}
	if meta.Cache != "kachick" || meta.Pin != "review-nixpkgs-100" || meta.LinkFarm != "/nix/store/1111-review-nixpkgs-100" {
		t.Errorf("meta = %+v", meta)
	}
	wantPkgs := []reviewmeta.StoreEntry{{Name: "root", StorePath: realRoot}}
	if !slices.Equal(meta.Packages, wantPkgs) {
		t.Errorf("meta.Packages = %+v, want %+v", meta.Packages, wantPkgs)
	}
}

func TestRunReviewPushRecordsSkipReasonOverSizeLimit(t *testing.T) {
	base := t.TempDir()
	cacheDir := filepath.Join(base, "cache")
	resultsDir := filepath.Join(cacheDir, "nixpkgs-review", "pr-101", "results")
	if err := os.MkdirAll(resultsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(base, "huge-pkg")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(resultsDir, "huge")); err != nil {
		t.Fatal(err)
	}

	runner := &fakeRunner{
		captureFunc: func(name string, args ...string) ([]byte, []byte, error) {
			if name == "nix" && args[0] == "path-info" {
				return []byte(target + " 9999\n"), nil, nil
			}
			return nil, nil, fmt.Errorf("unexpected call: %s %v", name, args)
		},
	}

	var logs bytes.Buffer
	err := runReviewPush(context.Background(), reviewOptions{
		cache:     "kachick",
		cacheDir:  cacheDir,
		flakeDir:  base,
		prNumber:  "101",
		keepDays:  21,
		maxBytes:  1000,
		authToken: "dummy-token",
	}, runner, &logs)
	if err != nil {
		t.Fatalf("runReviewPush() error = %v", err)
	}

	metaPath := filepath.Join(cacheDir, "nixpkgs-review", reviewmeta.CachixMetaFileName)
	meta, err := reviewmeta.ReadJSON[reviewmeta.CachixPushMeta](metaPath)
	if err != nil {
		t.Fatalf("ReadJSON(%s) error = %v", metaPath, err)
	}
	if meta.LinkFarm != "" || len(meta.Packages) != 0 {
		t.Errorf("expected empty push paths on skip, got %+v", meta)
	}
	if !strings.Contains(meta.SkippedReason, "9999 bytes") {
		t.Errorf("SkippedReason = %q, want size limit reason", meta.SkippedReason)
	}
}

func TestRunBuildPushSkipsOverSizeLimit(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "pkg-out")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(base, "result")); err != nil {
		t.Fatal(err)
	}

	runner := &fakeRunner{
		captureFunc: func(name string, args ...string) ([]byte, []byte, error) {
			if name == "nix" && args[0] == "path-info" {
				return []byte(target + " 9999\n"), nil, nil
			}
			return nil, nil, fmt.Errorf("unexpected call: %s %v", name, args)
		},
	}

	var logs bytes.Buffer
	err := runBuildPush(context.Background(), buildOptions{
		cache:       "kachick",
		workDir:     base,
		flakeDir:    base,
		packageName: "gnugrep",
		ref:         "feat/test",
		keepDays:    21,
		maxBytes:    1000,
		authToken:   "dummy-token",
	}, runner, &logs)
	if err != nil {
		t.Fatalf("runBuildPush() error = %v", err)
	}
	if len(runner.interactiveLogs) != 0 {
		t.Errorf("expected no cachix calls when over size limit, got %v", runner.interactiveLogs)
	}
	if !strings.Contains(logs.String(), "::warning::Skipping Cachix push") {
		t.Errorf("expected size warning, got %q", logs.String())
	}
}

func TestRunBuildPushSkipsWithoutToken(t *testing.T) {
	runner := &fakeRunner{}
	var logs bytes.Buffer
	err := runBuildPush(context.Background(), buildOptions{
		cache:       "kachick",
		workDir:     t.TempDir(),
		flakeDir:    t.TempDir(),
		packageName: "gnugrep",
		ref:         "main",
		keepDays:    21,
		maxBytes:    defaultMaxBytes,
		authToken:   "",
	}, runner, &logs)
	if err != nil {
		t.Fatalf("runBuildPush() error = %v", err)
	}
	if !strings.Contains(logs.String(), "skipping Cachix push") {
		t.Errorf("expected skip log, got %q", logs.String())
	}
}
