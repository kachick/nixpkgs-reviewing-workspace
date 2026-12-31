package reviewmeta

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	CachixMetaFileName   = "cachix-push.json"
	PackageTreesFileName = "package-trees.json"

	WorkspaceSectionComment = "<!-- Workspace-only notes below. Do not paste upstream. -->"
	WorkspaceSectionHeading = "## Workspace Info (Do not paste upstream)"
)

type StoreEntry struct {
	Name      string `json:"name"`
	StorePath string `json:"store_path"`
}

type CachixPushMeta struct {
	Cache         string       `json:"cache"`
	Pin           string       `json:"pin"`
	LinkFarm      string       `json:"link_farm,omitzero"`
	Packages      []StoreEntry `json:"packages,omitzero"`
	SkippedReason string       `json:"skipped_reason,omitzero"`
}

type PackageTree struct {
	Name      string `json:"name"`
	StorePath string `json:"store_path"`
	Tree      string `json:"tree"`
	Truncated bool   `json:"truncated,omitzero"`
}

type PlatformTrees struct {
	Platform string        `json:"platform"`
	Packages []PackageTree `json:"packages"`
}

type JobStatus struct {
	Name       string
	URL        string
	Status     string
	Conclusion string
}

func WriteJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(v, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func ReadJSON[T any](path string) (T, error) {
	var zero T
	data, err := os.ReadFile(path)
	if err != nil {
		return zero, err
	}
	var v T
	if err := json.Unmarshal(data, &v, json.RejectUnknownMembers(true)); err != nil {
		return zero, err
	}
	return v, nil
}

func FindFirstResultsDir(cacheDir string) (string, error) {
	root := filepath.Join(cacheDir, "nixpkgs-review")
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}

	var dirs []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "results" {
			dirs = append(dirs, path)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(dirs) == 0 {
		return "", nil
	}
	slices.Sort(dirs)
	return dirs[0], nil
}

func CollectEntriesFromPaths(paths []string) ([]StoreEntry, []string, error) {
	sorted := slices.Clone(paths)
	slices.Sort(sorted)

	var entries []StoreEntry
	seen := make(map[string]struct{})
	var uniquePaths []string

	for _, item := range sorted {
		if _, err := os.Stat(item); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, nil, err
		}
		target, err := filepath.EvalSymlinks(item)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, nil, err
		}
		entries = append(entries, StoreEntry{
			Name:      filepath.Base(item),
			StorePath: target,
		})
		if _, ok := seen[target]; !ok {
			seen[target] = struct{}{}
			uniquePaths = append(uniquePaths, target)
		}
	}
	slices.Sort(uniquePaths)
	return entries, uniquePaths, nil
}

// FilterRootTargets excludes downstream rebuilds that depend on another target in uniqueTargets.
func FilterRootTargets(uniqueTargets []string, requisites map[string]map[string]struct{}) []string {
	if len(uniqueTargets) <= 1 {
		return uniqueTargets
	}

	var roots []string
	for _, target := range uniqueTargets {
		reqs := requisites[target]
		dependsOnOther := false
		for _, other := range uniqueTargets {
			if other == target {
				continue
			}
			if _, ok := reqs[other]; ok {
				dependsOnOther = true
				break
			}
		}
		if !dependsOnOther {
			roots = append(roots, target)
		}
	}
	if len(roots) == 0 {
		return uniqueTargets
	}
	return roots
}

func ResolveRootEntries(
	ctx context.Context,
	resultsDir string,
	queryRequisites func(ctx context.Context, storePath string) ([]string, error),
) ([]StoreEntry, []string, error) {
	dirEntries, err := os.ReadDir(resultsDir)
	if err != nil {
		return nil, nil, err
	}
	itemPaths := make([]string, 0, len(dirEntries))
	for _, de := range dirEntries {
		itemPaths = append(itemPaths, filepath.Join(resultsDir, de.Name()))
	}

	entries, uniquePaths, err := CollectEntriesFromPaths(itemPaths)
	if err != nil {
		return nil, nil, err
	}
	if len(uniquePaths) <= 1 {
		return entries, uniquePaths, nil
	}

	reqs := make(map[string]map[string]struct{}, len(uniquePaths))
	for _, target := range uniquePaths {
		paths, err := queryRequisites(ctx, target)
		if err != nil {
			return nil, nil, err
		}
		set := make(map[string]struct{}, len(paths))
		for _, p := range paths {
			set[p] = struct{}{}
		}
		reqs[target] = set
	}

	rootTargets := FilterRootTargets(uniquePaths, reqs)
	keepSet := make(map[string]struct{}, len(rootTargets))
	for _, t := range rootTargets {
		keepSet[t] = struct{}{}
	}
	filteredEntries := make([]StoreEntry, 0, len(entries))
	for _, e := range entries {
		if _, ok := keepSet[e.StorePath]; ok {
			filteredEntries = append(filteredEntries, e)
		}
	}
	return filteredEntries, rootTargets, nil
}

func FormatIncompleteJobsSection(failed, pending []JobStatus) string {
	if len(failed) == 0 && len(pending) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("### Incomplete Jobs\n")
	if len(failed) > 0 {
		b.WriteString("\nMissing results from these jobs:\n\n")
		for _, job := range failed {
			fmt.Fprintf(&b, "- [%s](%s): %s\n", job.Name, job.URL, job.Conclusion)
		}
	}
	if len(pending) > 0 {
		b.WriteString("\nStill running or queued:\n\n")
		for _, job := range pending {
			fmt.Fprintf(&b, "- [%s](%s): %s\n", job.Name, job.URL, job.Status)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// AppendWorkspaceSection appends clearly separated workspace-only notes after the upstream report.
func AppendWorkspaceSection(report string, sections ...string) string {
	var nonEmpty []string
	for _, s := range sections {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" {
			nonEmpty = append(nonEmpty, trimmed)
		}
	}
	if len(nonEmpty) == 0 {
		return report
	}

	var b strings.Builder
	b.WriteString(strings.TrimRight(report, "\n"))
	b.WriteString("\n\n---\n\n")
	b.WriteString(WorkspaceSectionComment)
	b.WriteString("\n\n")
	b.WriteString(WorkspaceSectionHeading)
	for _, s := range nonEmpty {
		b.WriteString("\n\n")
		b.WriteString(s)
	}
	b.WriteByte('\n')
	return b.String()
}
