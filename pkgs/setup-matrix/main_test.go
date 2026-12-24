package main

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBuildReviewMatrix(t *testing.T) {
	t.Run("all targets enabled", func(t *testing.T) {
		got, err := buildReviewMatrix(config{
			prNumber:             "42",
			args:                 "--package-regex '^foo_.*'",
			x86_64Linux:          true,
			aarch64Linux:         true,
			aarch64Darwin:        true,
			aarch64DarwinRelaxed: true,
		})
		if err != nil {
			t.Fatalf("buildReviewMatrix() error = %v", err)
		}

		var entries []targetEntry
		if err := json.Unmarshal([]byte(got), &entries); err != nil {
			t.Fatalf("unmarshal matrix: %v", err)
		}
		want := []targetEntry{
			{Name: "x86_64-linux", Runner: "ubuntu-26.04", Sandbox: true, AssetName: "X64-Linux"},
			{Name: "aarch64-linux", Runner: "ubuntu-26.04-arm", Sandbox: true, AssetName: "ARM64-Linux"},
			{Name: "aarch64-darwin (sandbox=true)", Runner: "macos-26", Sandbox: true, AssetName: "ARM64-macOS-sandbox-true"},
		}
		if !slices.Equal(entries, want) {
			t.Errorf("entries = %+v, want %+v", entries, want)
		}
	})

	t.Run("only darwin relaxed produces empty JSON array", func(t *testing.T) {
		got, err := buildReviewMatrix(config{
			prNumber:             "123",
			aarch64DarwinRelaxed: true,
		})
		if err != nil {
			t.Fatalf("buildReviewMatrix() error = %v", err)
		}
		if got != "[]" {
			t.Errorf("got = %q, want %q", got, "[]")
		}
	})

	t.Run("rejects missing pr-number and args", func(t *testing.T) {
		_, err := buildReviewMatrix(config{x86_64Linux: true})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("rejects invalid pr-number", func(t *testing.T) {
		for _, bad := range []string{"0", "-1", "042", "42.0", "abc"} {
			if _, err := buildReviewMatrix(config{prNumber: bad, x86_64Linux: true}); err == nil {
				t.Errorf("expected error for prNumber=%q, got nil", bad)
			}
		}
	})

	t.Run("rejects malformed args", func(t *testing.T) {
		_, err := buildReviewMatrix(config{
			args:        "--package-regex '^unclosed",
			x86_64Linux: true,
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("rejects zero targets", func(t *testing.T) {
		_, err := buildReviewMatrix(config{prNumber: "1"})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

func TestBuildPackageMatrix(t *testing.T) {
	t.Run("expands targets and pnames with sanitized artifact names", func(t *testing.T) {
		got, err := buildPackageMatrix(config{
			pnamesJSON:           `["gnugrep", "crystal_1_16"]`,
			ref:                  "feat/test:1",
			x86_64Linux:          true,
			aarch64DarwinRelaxed: true,
		})
		if err != nil {
			t.Fatalf("buildPackageMatrix() error = %v", err)
		}

		var entries []buildMatrixEntry
		if err := json.Unmarshal([]byte(got), &entries); err != nil {
			t.Fatalf("unmarshal matrix: %v", err)
		}
		want := []buildMatrixEntry{
			{
				Name:         "x86_64-linux",
				Runner:       "ubuntu-26.04",
				Sandbox:      true,
				AssetName:    "X64-Linux",
				Pname:        "gnugrep",
				ArtifactName: "build-gnugrep-feat-test-1-X64-Linux",
			},
			{
				Name:         "x86_64-linux",
				Runner:       "ubuntu-26.04",
				Sandbox:      true,
				AssetName:    "X64-Linux",
				Pname:        "crystal_1_16",
				ArtifactName: "build-crystal_1_16-feat-test-1-X64-Linux",
			},
			{
				Name:         "aarch64-darwin (sandbox=false)",
				Runner:       "macos-26",
				Sandbox:      false,
				AssetName:    "ARM64-macOS-sandbox-false",
				Pname:        "gnugrep",
				ArtifactName: "build-gnugrep-feat-test-1-ARM64-macOS-sandbox-false",
			},
			{
				Name:         "aarch64-darwin (sandbox=false)",
				Runner:       "macos-26",
				Sandbox:      false,
				AssetName:    "ARM64-macOS-sandbox-false",
				Pname:        "crystal_1_16",
				ArtifactName: "build-crystal_1_16-feat-test-1-ARM64-macOS-sandbox-false",
			},
		}
		if !slices.Equal(entries, want) {
			t.Errorf("entries = %+v, want %+v", entries, want)
		}
	})

	t.Run("rejects invalid pnames JSON", func(t *testing.T) {
		_, err := buildPackageMatrix(config{
			pnamesJSON:  `not-json`,
			ref:         "main",
			x86_64Linux: true,
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("rejects empty pnames", func(t *testing.T) {
		_, err := buildPackageMatrix(config{
			pnamesJSON:  `[]`,
			ref:         "main",
			x86_64Linux: true,
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

func TestRunWritesGithubOutput(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "github-output.txt")
	var stdout bytes.Buffer
	err := run(config{
		mode:         "review",
		prNumber:     "99",
		x86_64Linux:  true,
		githubOutput: outPath,
	}, &stdout)
	if err != nil {
		t.Fatalf("run() error = %v", err)
	}
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout when writing to file, got %q", stdout.String())
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read github-output: %v", err)
	}
	if !strings.HasPrefix(string(raw), "matrix=[") || !strings.HasSuffix(string(raw), "]\n") {
		t.Errorf("unexpected output content: %q", string(raw))
	}
}
