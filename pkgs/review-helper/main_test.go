package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type fakeRunner struct {
	name string
	args []string
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) error {
	f.name = name
	f.args = args
	return nil
}

func TestBuildReviewArgs(t *testing.T) {
	tests := []struct {
		name      string
		prNumber  string
		runTests  bool
		extraArgs string
		want      []string
		wantErr   bool
	}{
		{
			name:     "pr number only",
			prNumber: "12345",
			want:     []string{"pr", "12345", "--print-result"},
		},
		{
			name:      "pr number with tests and quoted regex",
			prNumber:  "12345",
			runTests:  true,
			extraArgs: "--package-regex '^crystal_.*' -P heavy",
			want:      []string{"pr", "12345", "--print-result", "--tests", "--package-regex", "^crystal_.*", "-P", "heavy"},
		},
		{
			name:      "raw args without pr number",
			extraArgs: "rev HEAD -p hello",
			want:      []string{"rev", "HEAD", "-p", "hello"},
		},
		{
			name:    "rejects empty inputs",
			wantErr: true,
		},
		{
			name:      "rejects malformed args",
			extraArgs: "--package-regex '^unclosed",
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := buildReviewArgs(tt.prNumber, tt.runTests, tt.extraArgs)
			if (err != nil) != tt.wantErr {
				t.Fatalf("buildReviewArgs() error = %v, wantErr = %v", err, tt.wantErr)
			}
			if !tt.wantErr && !slices.Equal(got, tt.want) {
				t.Errorf("buildReviewArgs() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestRunReview(t *testing.T) {
	runner := &fakeRunner{}
	err := runReview(context.Background(), "42", true, `-p foo`, runner)
	if err != nil {
		t.Fatalf("runReview() error = %v", err)
	}
	if runner.name != "nixpkgs-review" {
		t.Errorf("runner.name = %q, want %q", runner.name, "nixpkgs-review")
	}
	want := []string{"pr", "42", "--print-result", "--tests", "-p", "foo"}
	if !slices.Equal(runner.args, want) {
		t.Errorf("runner.args = %#v, want %#v", runner.args, want)
	}
}

func TestAnnotateDarwinReports(t *testing.T) {
	cacheDir := t.TempDir()
	reportDir := filepath.Join(cacheDir, "nixpkgs-review", "pr-42")
	if err := os.MkdirAll(reportDir, 0o755); err != nil {
		t.Fatal(err)
	}
	reportPath := filepath.Join(reportDir, "report.md")
	input := "Result\n---\n### `aarch64-darwin`\n1 package built\n"
	if err := os.WriteFile(reportPath, []byte(input), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := annotateDarwinReports(cacheDir, "false"); err != nil {
		t.Fatalf("annotateDarwinReports() error = %v", err)
	}

	got, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "Result\n---\n### `aarch64-darwin` (sandbox=false)\n1 package built\n"
	if string(got) != want {
		t.Errorf("report = %q, want %q", string(got), want)
	}

	// Re-running must be idempotent.
	if err := annotateDarwinReports(cacheDir, "false"); err != nil {
		t.Fatalf("second annotateDarwinReports() error = %v", err)
	}
	got2, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got2) != want {
		t.Errorf("idempotent report = %q, want %q", string(got2), want)
	}

	if err := annotateDarwinReports(cacheDir, "invalid"); err == nil {
		t.Error("expected error for invalid sandbox value, got nil")
	}
}

func TestWriteStepSummary(t *testing.T) {
	cacheDir := t.TempDir()
	reportDir := filepath.Join(cacheDir, "nixpkgs-review", "pr-1")
	if err := os.MkdirAll(reportDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reportDir, "report.md"), []byte("report body\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	summaryPath := filepath.Join(t.TempDir(), "summary.md")
	if err := writeStepSummary(cacheDir, summaryPath); err != nil {
		t.Fatalf("writeStepSummary() error = %v", err)
	}

	got, err := os.ReadFile(summaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "report body\n" {
		t.Errorf("summary = %q, want %q", string(got), "report body\n")
	}
}

func TestSanitizeCache(t *testing.T) {
	base := t.TempDir()
	cacheDir := filepath.Join(base, "cache")
	reviewDir := filepath.Join(cacheDir, "nixpkgs-review", "pr-144")
	resultsDir := filepath.Join(reviewDir, "results")
	if err := os.MkdirAll(resultsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// External directory (simulating /nix/store) containing a file with colons.
	storePkg := filepath.Join(base, "store-pkg")
	manDir := filepath.Join(storePkg, "share", "man", "man3")
	if err := os.MkdirAll(manDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manDir, "TakTuk::Pilot.3.gz"), []byte("manpage"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Clean external directory that should remain a symlink.
	cleanStorePkg := filepath.Join(base, "clean-pkg")
	if err := os.MkdirAll(filepath.Join(cleanStorePkg, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cleanStorePkg, "bin", "hello"), []byte("ok"), 0o755); err != nil {
		t.Fatal(err)
	}

	badLink := filepath.Join(resultsDir, "taktuk")
	cleanLink := filepath.Join(resultsDir, "hello")
	if err := os.Symlink(storePkg, badLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cleanStorePkg, cleanLink); err != nil {
		t.Fatal(err)
	}

	// Direct nested file and directory with disallowed characters.
	badSubDir := filepath.Join(reviewDir, "dir:bad")
	if err := os.MkdirAll(badSubDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badSubDir, "file*name?.log"), []byte("log"), 0o644); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	if err := sanitizeCache(cacheDir, &logs); err != nil {
		t.Fatalf("sanitizeCache() error = %v", err)
	}

	// Problematic symlink should be replaced with .tar.gz archive.
	if _, err := os.Lstat(badLink); !os.IsNotExist(err) {
		t.Errorf("expected problematic symlink %s to be removed", badLink)
	}
	archivePath := badLink + ".tar.gz"
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatalf("expected archive %s: %v", archivePath, err)
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	var archivedNames []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		archivedNames = append(archivedNames, hdr.Name)
	}
	if !slices.Contains(archivedNames, "share/man/man3/TakTuk::Pilot.3.gz") {
		t.Errorf("archive missing expected file, got %v", archivedNames)
	}

	// Clean symlink should remain untouched.
	if _, err := os.Lstat(cleanLink); err != nil {
		t.Errorf("expected clean symlink %s to remain: %v", cleanLink, err)
	}

	// Direct bad dir and file should both be sanitized.
	wantSanitized := filepath.Join(reviewDir, "dir_bad", "file_name_.log")
	if _, err := os.Stat(wantSanitized); err != nil {
		t.Errorf("expected sanitized file %s: %v", wantSanitized, err)
	}
}
