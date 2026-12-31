package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kachick/nixpkgs-reviewing-workspace/internal/reviewmeta"
)

func TestFindCachixMetaAndPlatformTreesOrdered(t *testing.T) {
	dir := t.TempDir()

	macDir := filepath.Join(dir, "nixpkgs-review-files-pr-1-ARM64-macOS-sandbox-false")
	linuxDir := filepath.Join(dir, "nixpkgs-review-files-pr-1-X64-Linux")
	armLinuxDir := filepath.Join(dir, "nixpkgs-review-files-pr-1-ARM64-Linux")
	for _, d := range []string{macDir, linuxDir, armLinuxDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cachixMeta := reviewmeta.CachixPushMeta{
		Cache:    "kachick",
		Pin:      "review-nixpkgs-1",
		LinkFarm: "/nix/store/aaaa-review-nixpkgs-1",
		Packages: []reviewmeta.StoreEntry{
			{Name: "rumdl-x86_64-linux", StorePath: "/nix/store/bbbb-rumdl"},
		},
	}
	if err := reviewmeta.WriteJSON(filepath.Join(linuxDir, reviewmeta.CachixMetaFileName), &cachixMeta); err != nil {
		t.Fatal(err)
	}

	for _, item := range []struct {
		dir      string
		platform string
	}{
		{macDir, "aarch64-darwin (sandbox=false)"},
		{armLinuxDir, "aarch64-linux"},
		{linuxDir, "x86_64-linux"},
	} {
		pt := reviewmeta.PlatformTrees{
			Platform: item.platform,
			Packages: []reviewmeta.PackageTree{
				{Name: "rumdl", StorePath: "/nix/store/bbbb-rumdl", Tree: ".\n└── bin/"},
			},
		}
		if err := reviewmeta.WriteJSON(filepath.Join(item.dir, reviewmeta.PackageTreesFileName), &pt); err != nil {
			t.Fatal(err)
		}
	}

	gotCachix, err := findCachixMeta(dir)
	if err != nil {
		t.Fatalf("findCachixMeta() error = %v", err)
	}
	if len(gotCachix) != 1 || gotCachix[0].LinkFarm != cachixMeta.LinkFarm {
		t.Errorf("gotCachix = %+v", gotCachix)
	}

	gotTrees, err := findPlatformTrees(dir)
	if err != nil {
		t.Fatalf("findPlatformTrees() error = %v", err)
	}
	if len(gotTrees) != 3 {
		t.Fatalf("len(gotTrees) = %d, want 3", len(gotTrees))
	}
	wantOrder := []string{"x86_64-linux", "aarch64-linux", "aarch64-darwin (sandbox=false)"}
	for i, want := range wantOrder {
		if gotTrees[i].Platform != want {
			t.Errorf("gotTrees[%d].Platform = %q, want %q", i, gotTrees[i].Platform, want)
		}
	}
}

func TestFormatCachixSection(t *testing.T) {
	t.Run("pushed packages", func(t *testing.T) {
		got := formatCachixSection([]reviewmeta.CachixPushMeta{{
			Cache:    "kachick",
			Pin:      "review-nixpkgs-42",
			LinkFarm: "/nix/store/1111-review-nixpkgs-42",
			Packages: []reviewmeta.StoreEntry{
				{Name: "rumdl-x86_64-linux", StorePath: "/nix/store/2222-rumdl"},
			},
		}})
		want := strings.Join([]string{
			"### Cachix",
			"",
			"- Cache: `kachick`",
			"- Pin: `review-nixpkgs-42`",
			"- Link farm: `/nix/store/1111-review-nixpkgs-42`",
			"- Packages:",
			"  - `rumdl-x86_64-linux`: `/nix/store/2222-rumdl`",
		}, "\n")
		if got != want {
			t.Errorf("formatCachixSection() =\n%s\nwant =\n%s", got, want)
		}
	})

	t.Run("skipped over size limit", func(t *testing.T) {
		got := formatCachixSection([]reviewmeta.CachixPushMeta{{
			Cache:         "kachick",
			Pin:           "review-nixpkgs-42",
			SkippedReason: "total package size (3000 bytes) exceeds 1000 byte limit",
		}})
		if !strings.Contains(got, "- Skipped: total package size") {
			t.Errorf("expected skip reason, got:\n%s", got)
		}
	})
}

func TestFormatPackageTreesSection(t *testing.T) {
	t.Run("renders per-platform details and escapes backticks in fence", func(t *testing.T) {
		got := formatPackageTreesSection([]reviewmeta.PlatformTrees{
			{
				Platform: "x86_64-linux",
				Packages: []reviewmeta.PackageTree{
					{Name: "demo-x86_64-linux", Tree: ".\n└── weird```file"},
				},
			},
			{
				Platform: "aarch64-darwin (sandbox=true)",
				Packages: []reviewmeta.PackageTree{
					{Name: "demo-a", Tree: ".\n└── bin/"},
					{Name: "demo-b", Tree: ".\n└── lib/"},
				},
			},
		}, maxTreesSectionChars)

		for _, wantPart := range []string{
			"### Package Trees",
			"<summary><code>x86_64-linux</code> (1 package)</summary>",
			"#### `demo-x86_64-linux`\n\n````text\n.\n└── weird```file\n````",
			"<summary><code>aarch64-darwin (sandbox=true)</code> (2 packages)</summary>",
		} {
			if !strings.Contains(got, wantPart) {
				t.Errorf("output missing %q:\n%s", wantPart, got)
			}
		}
	})

	t.Run("enforces character budget without leaving unclosed details", func(t *testing.T) {
		bigTree := ".\n" + strings.Repeat("├── file.txt\n", 100)
		got := formatPackageTreesSection([]reviewmeta.PlatformTrees{
			{
				Platform: "x86_64-linux",
				Packages: []reviewmeta.PackageTree{
					{Name: "small", Tree: ".\n└── bin/"},
					{Name: "big", Tree: bigTree},
				},
			},
		}, 400)

		if utf8.RuneCountInString(got) > 400 {
			t.Errorf("output length = %d, exceeds budget 400", utf8.RuneCountInString(got))
		}
		if strings.Count(got, "<details>") != strings.Count(got, "</details>") {
			t.Errorf("unbalanced <details> tags:\n%s", got)
		}
		if !strings.Contains(got, "Remaining package trees omitted") {
			t.Errorf("expected omission note, got:\n%s", got)
		}
	})
}

func TestAppendWorkspaceInfoCombinesAllSections(t *testing.T) {
	baseReport := "report\n\n---\n\n[Built in this run](https://example.com/run)\n"
	failed := []runJob{{Name: "review / aarch64-darwin (sandbox=false)", URL: "https://example.com/2", Conclusion: "cancelled"}}
	cachix := []reviewmeta.CachixPushMeta{{
		Cache:    "kachick",
		Pin:      "review-nixpkgs-99",
		LinkFarm: "/nix/store/aaaa-review-nixpkgs-99",
	}}
	trees := []reviewmeta.PlatformTrees{{
		Platform: "x86_64-linux",
		Packages: []reviewmeta.PackageTree{{Name: "pkg", Tree: ".\n└── bin/"}},
	}}

	got := appendWorkspaceInfo(baseReport, failed, nil, cachix, trees)
	for _, want := range []string{
		"[Built in this run](https://example.com/run)\n\n---\n\n<!-- Workspace-only notes below. Do not paste upstream. -->\n\n## Workspace Info (Do not paste upstream)",
		"### Incomplete Jobs",
		"### Cachix",
		"### Package Trees",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("combined report missing %q:\n%s", want, got)
		}
	}
}
