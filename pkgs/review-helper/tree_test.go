package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kachick/nixpkgs-reviewing-workspace/internal/reviewmeta"
)

func TestRenderPackageTree(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "share", "man"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin", ".tool-wrapped"), []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "tool"), []byte("wrap"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("tool", filepath.Join(root, "bin", "tool-alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "share", "man", "tool.1"), []byte("man"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, truncated, err := renderPackageTree(root, 50)
	if err != nil {
		t.Fatalf("renderPackageTree() error = %v", err)
	}
	if truncated {
		t.Errorf("truncated = true, want false")
	}

	want := strings.Join([]string{
		".",
		"├── bin/",
		"│   ├── .tool-wrapped",
		"│   ├── tool",
		"│   └── tool-alias -> tool",
		"└── share/",
		"    └── man/",
		"        └── tool.1",
	}, "\n")
	if got != want {
		t.Errorf("tree =\n%s\nwant =\n%s", got, want)
	}
}

func TestRenderPackageTreeTruncates(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b", "c", "d"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got, truncated, err := renderPackageTree(root, 2)
	if err != nil {
		t.Fatalf("renderPackageTree() error = %v", err)
	}
	if !truncated {
		t.Errorf("truncated = false, want true")
	}
	want := strings.Join([]string{
		".",
		"├── a",
		"├── b",
		"... (truncated at 2 entries)",
	}, "\n")
	if got != want {
		t.Errorf("tree =\n%s\nwant =\n%s", got, want)
	}
}

func TestRecordPackageTreesFiltersDownstream(t *testing.T) {
	base := t.TempDir()
	cacheDir := filepath.Join(base, "cache")
	resultsDir := filepath.Join(cacheDir, "nixpkgs-review", "pr-42", "results")
	if err := os.MkdirAll(resultsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	rootPkg := filepath.Join(base, "root-pkg")
	downstreamPkg := filepath.Join(base, "downstream-pkg")
	if err := os.MkdirAll(filepath.Join(rootPkg, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPkg, "bin", "hello"), []byte("ok"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(downstreamPkg, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(downstreamPkg, "bin", "down"), []byte("ok"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rootPkg, filepath.Join(resultsDir, "hello-x86_64-linux")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(downstreamPkg, filepath.Join(resultsDir, "down-x86_64-linux")); err != nil {
		t.Fatal(err)
	}

	realRoot, err := filepath.EvalSymlinks(rootPkg)
	if err != nil {
		t.Fatal(err)
	}
	realDown, err := filepath.EvalSymlinks(downstreamPkg)
	if err != nil {
		t.Fatal(err)
	}

	err = recordPackageTrees(context.Background(), cacheDir, "x86_64-linux", 50, func(_ context.Context, p string) ([]string, error) {
		if p == realDown {
			return []string{realRoot, realDown}, nil
		}
		return []string{realRoot}, nil
	})
	if err != nil {
		t.Fatalf("recordPackageTrees() error = %v", err)
	}

	metaPath := filepath.Join(cacheDir, "nixpkgs-review", reviewmeta.PackageTreesFileName)
	got, err := reviewmeta.ReadJSON[reviewmeta.PlatformTrees](metaPath)
	if err != nil {
		t.Fatalf("ReadJSON() error = %v", err)
	}
	if got.Platform != "x86_64-linux" {
		t.Errorf("Platform = %q, want %q", got.Platform, "x86_64-linux")
	}
	if len(got.Packages) != 1 || got.Packages[0].Name != "hello-x86_64-linux" {
		t.Fatalf("Packages = %+v, want only hello-x86_64-linux", got.Packages)
	}
	if !strings.Contains(got.Packages[0].Tree, "└── hello") {
		t.Errorf("Tree = %q, want hello binary", got.Packages[0].Tree)
	}
}
