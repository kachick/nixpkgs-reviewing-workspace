package main

import (
	"bufio"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const maxRunLogicalLines = 6

var (
	buildGoModulePattern  = regexp.MustCompile(`\bbuildGo(?:\d+)?Module\b`)
	vendorHashNullPattern = regexp.MustCompile(`\bvendorHash\s*=\s*null\s*;`)
	vendorHashAnyPattern  = regexp.MustCompile(`\bvendorHash\s*=`)
	setupGoUsesPattern    = regexp.MustCompile(`^(?:-\s+)?uses:\s+actions/setup-go@`)
	cacheFalsePattern     = regexp.MustCompile(`^cache:\s*['"]?false['"]?$`)

	shellControlKeywords = regexp.MustCompile(`(?:^|[;&|]\s*)(?:if|then|elif|else|fi|for|while|until|case|esac|select)(?:\s|$|;)`)
	shellForbiddenSyntax = []struct {
		pattern *regexp.Regexp
		reason  string
	}{
		{regexp.MustCompile(`\bIFS=`), "IFS manipulation"},
		{regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*\+?=+\(`), "shell array manipulation"},
		{regexp.MustCompile(`\$\{#`), "shell array/string length expansion"},
		{regexp.MustCompile(`(?:^|[;&|]\s*)ruby(?:\s|$)`), "inline ruby"},
		{regexp.MustCompile(`(?:^|[;&|]\s*)python3?(?:\s|$)`), "inline python"},
		{regexp.MustCompile(`(?:^|[;&|]\s*)perl(?:\s|$)`), "inline perl"},
		{regexp.MustCompile(`(?:^|[;&|]\s*)awk(?:\s|$)`), "inline awk"},
		{regexp.MustCompile(`(?:^|[;&|]\s*)node\s+-e\b`), "inline node"},
		{regexp.MustCompile(`(?:^|[;&|]\s*)(?:ba|z|da)?sh\s+-c\b`), "nested shell -c"},
	}
)

func stripComment(line, prefix string) string {
	if before, _, ok := strings.Cut(line, prefix); ok {
		return before
	}
	return line
}

func checkGoMod(repoRoot string) []string {
	var errs []string

	rootMod := filepath.Join(repoRoot, "go.mod")
	data, err := os.ReadFile(rootMod)
	if err != nil {
		return []string{fmt.Sprintf("read root go.mod: %v", err)}
	}

	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(stripComment(scanner.Text(), "//"))
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		switch fields[0] {
		case "require", "replace":
			errs = append(errs, fmt.Sprintf("go.mod:%d: third-party directive %q is forbidden (keep vendorHash = null)", lineNo, fields[0]))
		}
	}
	if err := scanner.Err(); err != nil {
		errs = append(errs, fmt.Sprintf("scan go.mod: %v", err))
	}

	for _, forbidden := range []string{"go.sum", "go.work"} {
		if _, err := os.Stat(filepath.Join(repoRoot, forbidden)); err == nil {
			errs = append(errs, fmt.Sprintf("%s: must not exist (use a single dependency-free root go.mod)", forbidden))
		}
	}

	for _, sub := range []string{"pkgs", "cmd", "internal"} {
		subDir := filepath.Join(repoRoot, sub)
		if _, err := os.Stat(subDir); os.IsNotExist(err) {
			continue
		}
		walkErr := filepath.WalkDir(subDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && (d.Name() == "go.mod" || d.Name() == "go.sum") {
				rel, relErr := filepath.Rel(repoRoot, path)
				if relErr != nil {
					rel = path
				}
				errs = append(errs, fmt.Sprintf("%s: nested Go module file is forbidden (use root go.mod)", rel))
			}
			return nil
		})
		if walkErr != nil {
			errs = append(errs, fmt.Sprintf("walk %s: %v", sub, walkErr))
		}
	}

	return errs
}

func checkNixVendorHash(repoRoot string) []string {
	var errs []string
	pkgsDir := filepath.Join(repoRoot, "pkgs")
	if _, err := os.Stat(pkgsDir); os.IsNotExist(err) {
		return nil
	}

	walkErr := filepath.WalkDir(pkgsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".nix" {
			return nil
		}

		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		var cleaned strings.Builder
		scanner := bufio.NewScanner(strings.NewReader(string(raw)))
		for scanner.Scan() {
			cleaned.WriteString(stripComment(scanner.Text(), "#"))
			cleaned.WriteByte('\n')
		}
		if err := scanner.Err(); err != nil {
			return err
		}
		content := cleaned.String()

		if !buildGoModulePattern.MatchString(content) {
			return nil
		}

		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			rel = path
		}

		if !vendorHashNullPattern.MatchString(content) {
			errs = append(errs, fmt.Sprintf("%s: Go package must set vendorHash = null;", rel))
			return nil
		}

		for line := range strings.SplitSeq(content, "\n") {
			if vendorHashAnyPattern.MatchString(line) && !vendorHashNullPattern.MatchString(line) {
				errs = append(errs, fmt.Sprintf("%s: non-null vendorHash is forbidden", rel))
			}
		}
		return nil
	})
	if walkErr != nil {
		errs = append(errs, fmt.Sprintf("walk pkgs: %v", walkErr))
	}

	return errs
}

type runBlock struct {
	startLine int
	lines     []string
}

func stripYAMLInlineComment(s string) string {
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
				return strings.TrimSpace(s[:i])
			}
		}
	}
	return strings.TrimSpace(s)
}

func checkSetupGoCache(filename, content string) []string {
	var errs []string
	lines := strings.Split(content, "\n")

	var stepLines []string
	stepIndent := -1
	stepStart := 0

	flush := func() {
		if len(stepLines) == 0 {
			return
		}
		isSetupGo := false
		hasCacheFalse := false
		for _, l := range stepLines {
			trimmed := stripYAMLInlineComment(strings.TrimSpace(l))
			if setupGoUsesPattern.MatchString(trimmed) {
				isSetupGo = true
			}
			if cacheFalsePattern.MatchString(trimmed) {
				hasCacheFalse = true
			}
		}
		if isSetupGo && !hasCacheFalse {
			errs = append(errs, fmt.Sprintf("%s:%d: actions/setup-go must set cache: false (go.mod has no third-party dependencies)", filename, stepStart))
		}
	}

	for idx, line := range lines {
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)

		if strings.HasPrefix(trimmed, "- ") {
			if stepIndent >= 0 {
				if indent > stepIndent {
					stepLines = append(stepLines, line)
					continue
				}
				flush()
				stepLines = nil
			}
			stepIndent = indent
			stepStart = idx + 1
			stepLines = append(stepLines, line)
			continue
		}

		if stepIndent >= 0 {
			if strings.TrimSpace(line) != "" && indent < stepIndent {
				flush()
				stepLines = nil
				stepIndent = -1
				continue
			}
			stepLines = append(stepLines, line)
		}
	}
	flush()

	return errs
}

func extractRunBlocks(content string) []runBlock {
	lines := strings.Split(content, "\n")
	var blocks []runBlock

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)

		keyPart := trimmed
		keyIndent := indent
		if rest, ok := strings.CutPrefix(trimmed, "- "); ok {
			keyPart = rest
			keyIndent = indent + 2
		}

		if !strings.HasPrefix(keyPart, "run:") {
			continue
		}

		val := stripYAMLInlineComment(strings.TrimSpace(strings.TrimPrefix(keyPart, "run:")))
		isBlockScalar := val == "|" || val == "|-" || val == "|+" || val == ">" || val == ">-" || val == ">+"
		if !isBlockScalar {
			unquoted := strings.Trim(val, `"'`)
			if unquoted != "" {
				blocks = append(blocks, runBlock{
					startLine: i + 1,
					lines:     []string{unquoted},
				})
			}
			continue
		}

		block := runBlock{startLine: i + 1}
		for i+1 < len(lines) {
			next := lines[i+1]
			if strings.TrimSpace(next) == "" {
				i++
				continue
			}
			nextIndent := len(next) - len(strings.TrimLeft(next, " "))
			if nextIndent <= keyIndent {
				break
			}
			block.lines = append(block.lines, strings.TrimSpace(next))
			i++
		}
		blocks = append(blocks, block)
	}

	return blocks
}

func joinLogicalShellLines(lines []string) []string {
	var logical []string
	var current strings.Builder

	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if current.Len() > 0 {
			current.WriteByte(' ')
		}
		if before, ok := strings.CutSuffix(trimmed, `\`); ok {
			current.WriteString(strings.TrimSpace(before))
			continue
		}
		current.WriteString(trimmed)
		logical = append(logical, current.String())
		current.Reset()
	}
	if current.Len() > 0 {
		logical = append(logical, current.String())
	}
	return logical
}

func checkRunBlocks(filename, content string) []string {
	var errs []string
	for _, block := range extractRunBlocks(content) {
		logical := joinLogicalShellLines(block.lines)
		if len(logical) > maxRunLogicalLines {
			errs = append(errs, fmt.Sprintf("%s:%d: run block has %d commands (max %d); move logic to a Go CLI under pkgs/", filename, block.startLine, len(logical), maxRunLogicalLines))
		}
		for _, cmd := range logical {
			if shellControlKeywords.MatchString(cmd) {
				errs = append(errs, fmt.Sprintf("%s:%d: shell control flow is forbidden in workflow YAML (%q); move logic to a Go CLI under pkgs/", filename, block.startLine, cmd))
			}
			for _, rule := range shellForbiddenSyntax {
				if rule.pattern.MatchString(cmd) {
					errs = append(errs, fmt.Sprintf("%s:%d: %s is forbidden in workflow YAML (%q); move logic to a Go CLI under pkgs/", filename, block.startLine, rule.reason, cmd))
				}
			}
		}
	}
	return errs
}

func checkWorkflows(repoRoot string) []string {
	wfDir := filepath.Join(repoRoot, ".github", "workflows")
	entries, err := os.ReadDir(wfDir)
	if err != nil {
		return []string{fmt.Sprintf("read workflows directory: %v", err)}
	}

	var files []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := filepath.Ext(entry.Name())
		if ext == ".yml" || ext == ".yaml" {
			files = append(files, entry.Name())
		}
	}
	slices.Sort(files)

	var errs []string
	for _, file := range files {
		rel := filepath.Join(".github", "workflows", file)
		raw, err := os.ReadFile(filepath.Join(wfDir, file))
		if err != nil {
			errs = append(errs, fmt.Sprintf("read %s: %v", rel, err))
			continue
		}
		content := string(raw)
		errs = append(errs, checkSetupGoCache(rel, content)...)
		errs = append(errs, checkRunBlocks(rel, content)...)
	}
	return errs
}

func checkAll(repoRoot string) []string {
	var errs []string
	errs = append(errs, checkGoMod(repoRoot)...)
	errs = append(errs, checkNixVendorHash(repoRoot)...)
	errs = append(errs, checkWorkflows(repoRoot)...)
	return errs
}

func main() {
	repoRoot := flag.String("repo-root", ".", "Path to repository root")
	flag.Parse()

	errs := checkAll(*repoRoot)
	if len(errs) > 0 {
		for _, msg := range errs {
			fmt.Fprintf(os.Stderr, "repocheck: %s\n", msg)
		}
		os.Exit(1)
	}
}
