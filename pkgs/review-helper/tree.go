package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kachick/nixpkgs-reviewing-workspace/internal/reviewmeta"
)

const defaultMaxTreeLines = 200

func queryNixRequisites(ctx context.Context, target string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "nix-store", "-q", "--requisites", target)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("nix-store --requisites %s failed: %w (%s)", target, err, strings.TrimSpace(stderr.String()))
	}
	return strings.Fields(stdout.String()), nil
}

func renderPackageTree(rootPath string, maxEntries int) (string, bool, error) {
	if maxEntries <= 0 {
		return "", false, errors.New("max-lines must be greater than zero")
	}

	info, err := os.Lstat(rootPath)
	if err != nil {
		return "", false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(rootPath)
		if err != nil {
			return "", false, err
		}
		return fmt.Sprintf(". -> %s", target), false, nil
	}
	if !info.IsDir() {
		return filepath.Base(rootPath), false, nil
	}

	var b strings.Builder
	b.WriteString(".")

	emitted := 0
	truncated := false

	var walk func(dir, prefix string) error
	walk = func(dir, prefix string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for i, entry := range entries {
			if emitted >= maxEntries {
				truncated = true
				return nil
			}
			emitted++

			isLast := i == len(entries)-1
			connector := "├── "
			childPrefix := "│   "
			if isLast {
				connector = "└── "
				childPrefix = "    "
			}

			name := entry.Name()
			fullPath := filepath.Join(dir, name)
			entryType := entry.Type()

			b.WriteByte('\n')
			b.WriteString(prefix)
			b.WriteString(connector)

			switch {
			case entryType&os.ModeSymlink != 0:
				target, err := os.Readlink(fullPath)
				if err != nil {
					return err
				}
				fmt.Fprintf(&b, "%s -> %s", name, target)
			case entryType.IsDir():
				b.WriteString(name)
				b.WriteByte('/')
				if err := walk(fullPath, prefix+childPrefix); err != nil {
					return err
				}
				if truncated {
					return nil
				}
			default:
				b.WriteString(name)
			}
		}
		return nil
	}

	if err := walk(rootPath, ""); err != nil {
		return "", false, err
	}
	if truncated {
		fmt.Fprintf(&b, "\n... (truncated at %d entries)", maxEntries)
	}
	return b.String(), truncated, nil
}

func recordPackageTrees(
	ctx context.Context,
	cacheDir, platform string,
	maxLines int,
	queryRequisites func(context.Context, string) ([]string, error),
) error {
	if strings.TrimSpace(platform) == "" {
		return errors.New("platform must not be empty")
	}

	resultsDir, err := reviewmeta.FindFirstResultsDir(cacheDir)
	if err != nil {
		return err
	}
	if resultsDir == "" {
		return nil
	}

	entries, _, err := reviewmeta.ResolveRootEntries(ctx, resultsDir, queryRequisites)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}

	packages := make([]reviewmeta.PackageTree, 0, len(entries))
	for _, entry := range entries {
		tree, truncated, err := renderPackageTree(entry.StorePath, maxLines)
		if err != nil {
			return fmt.Errorf("render tree for %s (%s): %w", entry.Name, entry.StorePath, err)
		}
		packages = append(packages, reviewmeta.PackageTree{
			Name:      entry.Name,
			StorePath: entry.StorePath,
			Tree:      tree,
			Truncated: truncated,
		})
	}

	out := reviewmeta.PlatformTrees{
		Platform: platform,
		Packages: packages,
	}
	metaPath := filepath.Join(cacheDir, "nixpkgs-review", reviewmeta.PackageTreesFileName)
	return reviewmeta.WriteJSON(metaPath, &out)
}
