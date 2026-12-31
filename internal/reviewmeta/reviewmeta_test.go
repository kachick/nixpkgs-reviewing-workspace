package reviewmeta

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestJSONRoundTripAndStrictDecode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", CachixMetaFileName)

	want := CachixPushMeta{
		Cache:    "kachick",
		Pin:      "review-nixpkgs-123",
		LinkFarm: "/nix/store/aaaa-review-nixpkgs-123",
		Packages: []StoreEntry{
			{Name: "rumdl-x86_64-linux", StorePath: "/nix/store/bbbb-rumdl-0.1.0"},
		},
	}
	if err := WriteJSON(path, &want); err != nil {
		t.Fatalf("WriteJSON() error = %v", err)
	}

	got, err := ReadJSON[CachixPushMeta](path)
	if err != nil {
		t.Fatalf("ReadJSON() error = %v", err)
	}
	if got.Cache != want.Cache || got.Pin != want.Pin || got.LinkFarm != want.LinkFarm || !slices.Equal(got.Packages, want.Packages) {
		t.Errorf("ReadJSON() = %+v, want %+v", got, want)
	}

	unknownPath := filepath.Join(dir, "unknown.json")
	if err := os.WriteFile(unknownPath, []byte(`{"cache":"kachick","extra_field":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadJSON[CachixPushMeta](unknownPath); err == nil {
		t.Error("expected ReadJSON to reject unknown fields")
	}
}

func TestFilterRootTargets(t *testing.T) {
	a := "/nix/store/aaaa-root"
	b := "/nix/store/bbbb-downstream"
	c := "/nix/store/cccc-independent"

	reqs := map[string]map[string]struct{}{
		a: {a: {}},
		b: {a: {}, b: {}},
		c: {c: {}},
	}

	got := FilterRootTargets([]string{a, b, c}, reqs)
	want := []string{a, c}
	if !slices.Equal(got, want) {
		t.Errorf("FilterRootTargets() = %v, want %v", got, want)
	}
}

func TestResolveRootEntries(t *testing.T) {
	base := t.TempDir()
	resultsDir := filepath.Join(base, "results")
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

	entries, uniquePaths, err := ResolveRootEntries(context.Background(), resultsDir, func(_ context.Context, p string) ([]string, error) {
		if p == realDownstream {
			return []string{realRoot, realDownstream}, nil
		}
		return []string{realRoot}, nil
	})
	if err != nil {
		t.Fatalf("ResolveRootEntries() error = %v", err)
	}

	wantEntries := []StoreEntry{{Name: "root", StorePath: realRoot}}
	if !slices.Equal(entries, wantEntries) {
		t.Errorf("entries = %+v, want %+v", entries, wantEntries)
	}
	if !slices.Equal(uniquePaths, []string{realRoot}) {
		t.Errorf("uniquePaths = %v, want [%s]", uniquePaths, realRoot)
	}
}

func TestAppendWorkspaceSection(t *testing.T) {
	baseReport := "hello\n\n---\n\n[Built in this run](https://example.com/run)\n"

	t.Run("keeps report untouched when all sections are empty", func(t *testing.T) {
		if got := AppendWorkspaceSection(baseReport, "", "  \n "); got != baseReport {
			t.Errorf("got = %q, want %q", got, baseReport)
		}
	})

	t.Run("separates workspace sections clearly after report", func(t *testing.T) {
		jobs := FormatIncompleteJobsSection(
			[]JobStatus{{Name: "review / x86_64-linux", URL: "https://example.com/1", Conclusion: "failure"}},
			[]JobStatus{{Name: "review / aarch64-darwin", URL: "https://example.com/2", Status: "queued"}},
		)
		got := AppendWorkspaceSection(baseReport, jobs, "### Cachix\n\n- Cache: `kachick`")

		for _, wantPart := range []string{
			"[Built in this run](https://example.com/run)\n\n---\n\n<!-- Workspace-only notes below. Do not paste upstream. -->\n\n## Workspace Info (Do not paste upstream)\n\n### Incomplete Jobs",
			"Missing results from these jobs:\n\n- [review / x86_64-linux](https://example.com/1): failure",
			"Still running or queued:\n\n- [review / aarch64-darwin](https://example.com/2): queued",
			"### Cachix\n\n- Cache: `kachick`\n",
		} {
			if !strings.Contains(got, wantPart) {
				t.Errorf("output missing %q:\n%s", wantPart, got)
			}
		}
	})
}
