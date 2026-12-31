package main

import (
	"fmt"
	"html"
	"io/fs"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/kachick/nixpkgs-reviewing-workspace/internal/reviewmeta"
)

const (
	// Keep combined reports safely below GitHub's 65,536-character issue body limit.
	maxGitHubIssueChars  = 60000
	maxTreesSectionChars = 32000
	workspaceOverhead    = 512
	minTreesBudget       = 256
)

func findFilesByName(dir, fileName string) ([]string, error) {
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && d.Name() == fileName {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	SortPaths(paths)
	return paths, nil
}

func findCachixMeta(dir string) ([]reviewmeta.CachixPushMeta, error) {
	paths, err := findFilesByName(dir, reviewmeta.CachixMetaFileName)
	if err != nil {
		return nil, err
	}
	metas := make([]reviewmeta.CachixPushMeta, 0, len(paths))
	for _, path := range paths {
		meta, err := reviewmeta.ReadJSON[reviewmeta.CachixPushMeta](path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		metas = append(metas, meta)
	}
	return metas, nil
}

func findPlatformTrees(dir string) ([]reviewmeta.PlatformTrees, error) {
	paths, err := findFilesByName(dir, reviewmeta.PackageTreesFileName)
	if err != nil {
		return nil, err
	}
	platforms := make([]reviewmeta.PlatformTrees, 0, len(paths))
	for _, path := range paths {
		pt, err := reviewmeta.ReadJSON[reviewmeta.PlatformTrees](path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		platforms = append(platforms, pt)
	}
	return platforms, nil
}

func formatCachixSection(metas []reviewmeta.CachixPushMeta) string {
	if len(metas) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("### Cachix")
	for _, meta := range metas {
		b.WriteString("\n\n")
		fmt.Fprintf(&b, "- Cache: `%s`\n", meta.Cache)
		fmt.Fprintf(&b, "- Pin: `%s`\n", meta.Pin)
		if meta.SkippedReason != "" {
			fmt.Fprintf(&b, "- Skipped: %s\n", meta.SkippedReason)
			continue
		}
		if meta.LinkFarm != "" {
			fmt.Fprintf(&b, "- Link farm: `%s`\n", meta.LinkFarm)
		}
		if len(meta.Packages) > 0 {
			b.WriteString("- Packages:\n")
			for _, pkg := range meta.Packages {
				fmt.Fprintf(&b, "  - `%s`: `%s`\n", pkg.Name, pkg.StorePath)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func codeFenceFor(content string) string {
	longest := 0
	current := 0
	for i := 0; i < len(content); i++ {
		if content[i] == '`' {
			current++
			if current > longest {
				longest = current
			}
		} else {
			current = 0
		}
	}
	fenceLen := max(3, longest+1)
	return strings.Repeat("`", fenceLen)
}

func formatPackageCount(n int) string {
	if n == 1 {
		return "1 package"
	}
	return fmt.Sprintf("%d packages", n)
}

func formatSinglePackageTree(pkg reviewmeta.PackageTree) string {
	fence := codeFenceFor(pkg.Tree)
	return fmt.Sprintf("#### `%s`\n\n%stext\n%s\n%s\n", pkg.Name, fence, pkg.Tree, fence)
}

func formatPackageTreesSection(platforms []reviewmeta.PlatformTrees, maxChars int) string {
	var nonEmpty []reviewmeta.PlatformTrees
	for _, pt := range platforms {
		if len(pt.Packages) > 0 {
			nonEmpty = append(nonEmpty, pt)
		}
	}
	if len(nonEmpty) == 0 {
		return ""
	}

	const omittedNote = "_Package trees omitted to stay within GitHub issue size limits._"
	const remainingOmittedNote = "_Remaining package trees omitted to stay within GitHub issue size limits._"

	if maxChars < minTreesBudget {
		return "### Package Trees\n\n" + omittedNote
	}

	var b strings.Builder
	b.WriteString("### Package Trees")
	omitted := false

	for _, pt := range nonEmpty {
		header := fmt.Sprintf("\n\n<details>\n<summary><code>%s</code> (%s)</summary>\n",
			html.EscapeString(pt.Platform),
			formatPackageCount(len(pt.Packages)),
		)
		const footer = "\n</details>"

		var pkgBlocks strings.Builder
		pkgAdded := 0
		platformOmitted := false

		for _, pkg := range pt.Packages {
			block := "\n" + formatSinglePackageTree(pkg)
			candidateLen := utf8.RuneCountInString(b.String()) +
				utf8.RuneCountInString(header) +
				utf8.RuneCountInString(pkgBlocks.String()) +
				utf8.RuneCountInString(block) +
				len(footer) +
				len("\n\n") +
				len(remainingOmittedNote)
			if candidateLen > maxChars {
				platformOmitted = true
				omitted = true
				break
			}
			pkgBlocks.WriteString(block)
			pkgAdded++
		}

		if pkgAdded > 0 {
			b.WriteString(header)
			b.WriteString(pkgBlocks.String())
			b.WriteString(footer)
		}
		if platformOmitted {
			break
		}
	}

	if omitted {
		b.WriteString("\n\n")
		b.WriteString(remainingOmittedNote)
	}
	return strings.TrimRight(b.String(), "\n")
}

func appendWorkspaceInfo(
	report string,
	failed, pending []runJob,
	cachixMetas []reviewmeta.CachixPushMeta,
	platformTrees []reviewmeta.PlatformTrees,
) string {
	jobsSection := reviewmeta.FormatIncompleteJobsSection(toJobStatuses(failed), toJobStatuses(pending))
	cachixSection := formatCachixSection(cachixMetas)

	usedChars := utf8.RuneCountInString(report) +
		utf8.RuneCountInString(jobsSection) +
		utf8.RuneCountInString(cachixSection) +
		workspaceOverhead
	treesBudget := min(maxTreesSectionChars, max(0, maxGitHubIssueChars-usedChars))
	treesSection := formatPackageTreesSection(platformTrees, treesBudget)

	return reviewmeta.AppendWorkspaceSection(report, jobsSection, cachixSection, treesSection)
}
