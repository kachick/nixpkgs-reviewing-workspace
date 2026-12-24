package main

import (
	"slices"
	"testing"
)

func TestSortPaths(t *testing.T) {
	paths := []string{
		"snapshots/nixpkgs-review-files-pr-489308-ARM64-macOS/pr-489308/report.md",
		"snapshots/nixpkgs-review-files-pr-489308-X64-Linux/pr-489308/report.md",
		"snapshots/nixpkgs-review-files-pr-489308-ARM64-Linux/pr-489308/report.md",
	}

	expected := []string{
		"snapshots/nixpkgs-review-files-pr-489308-X64-Linux/pr-489308/report.md",   // Tier 1, Linux
		"snapshots/nixpkgs-review-files-pr-489308-ARM64-Linux/pr-489308/report.md", // Tier 2, Linux
		"snapshots/nixpkgs-review-files-pr-489308-ARM64-macOS/pr-489308/report.md", // Tier 3, macOS
	}

	SortPaths(paths)

	if !slices.Equal(paths, expected) {
		t.Errorf("SortPaths() = %q, want %q", paths, expected)
	}
}

func TestSortPaths_DarwinSandboxVariants(t *testing.T) {
	paths := []string{
		"snapshots/nixpkgs-review-files-pr-489308-ARM64-macOS-sandbox-false/pr-489308/report.md",
		"snapshots/nixpkgs-review-files-pr-489308-X64-Linux/pr-489308/report.md",
		"snapshots/nixpkgs-review-files-pr-489308-ARM64-macOS-sandbox-true/pr-489308/report.md",
		"snapshots/nixpkgs-review-files-pr-489308-ARM64-Linux/pr-489308/report.md",
	}

	expected := []string{
		"snapshots/nixpkgs-review-files-pr-489308-X64-Linux/pr-489308/report.md",                 // Tier 1, Linux
		"snapshots/nixpkgs-review-files-pr-489308-ARM64-Linux/pr-489308/report.md",               // Tier 2, Linux
		"snapshots/nixpkgs-review-files-pr-489308-ARM64-macOS-sandbox-true/pr-489308/report.md",  // Tier 3, macOS, sandboxed
		"snapshots/nixpkgs-review-files-pr-489308-ARM64-macOS-sandbox-false/pr-489308/report.md", // Tier 3, macOS, relaxed
	}

	SortPaths(paths)

	if !slices.Equal(paths, expected) {
		t.Errorf("SortPaths() = %q, want %q", paths, expected)
	}
}
