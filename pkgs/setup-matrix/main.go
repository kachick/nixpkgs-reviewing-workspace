package main

import (
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/kachick/nixpkgs-reviewing-workspace/internal/shellwords"
)

var positiveIntPattern = regexp.MustCompile(`^[1-9][0-9]*$`)

type targetEntry struct {
	Name      string `json:"name"`
	Runner    string `json:"runner"`
	Sandbox   bool   `json:"sandbox"`
	AssetName string `json:"asset_name"`
}

type buildMatrixEntry struct {
	Name         string `json:"name"`
	Runner       string `json:"runner"`
	Sandbox      bool   `json:"sandbox"`
	AssetName    string `json:"asset_name"`
	Pname        string `json:"pname"`
	ArtifactName string `json:"artifact_name"`
}

type config struct {
	mode                 string
	x86_64Linux          bool
	aarch64Linux         bool
	aarch64Darwin        bool
	aarch64DarwinRelaxed bool
	prNumber             string
	args                 string
	pnamesJSON           string
	ref                  string
	githubOutput         string
}

func sanitizeArtifactName(raw string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '\r', '\n':
			return '-'
		default:
			return r
		}
	}, raw)
}

func buildReviewMatrix(cfg config) (string, error) {
	if cfg.prNumber == "" && cfg.args == "" {
		return "", errors.New(`specify at least "PR number" or "args"`)
	}
	if cfg.prNumber != "" && !positiveIntPattern.MatchString(cfg.prNumber) {
		return "", fmt.Errorf("pr-number %q is not a valid positive integer (e.g., 1, 42)", cfg.prNumber)
	}
	if cfg.args != "" {
		if _, err := shellwords.Split(cfg.args); err != nil {
			return "", fmt.Errorf("invalid args syntax: %w", err)
		}
	}

	targets := make([]targetEntry, 0, 3)
	if cfg.x86_64Linux {
		targets = append(targets, targetEntry{
			Name:      "x86_64-linux",
			Runner:    "ubuntu-26.04",
			Sandbox:   true,
			AssetName: "X64-Linux",
		})
	}
	if cfg.aarch64Linux {
		targets = append(targets, targetEntry{
			Name:      "aarch64-linux",
			Runner:    "ubuntu-26.04-arm",
			Sandbox:   true,
			AssetName: "ARM64-Linux",
		})
	}
	if cfg.aarch64Darwin {
		targets = append(targets, targetEntry{
			Name:      "aarch64-darwin (sandbox=true)",
			Runner:    "macos-26",
			Sandbox:   true,
			AssetName: "ARM64-macOS-sandbox-true",
		})
	}

	// aarch64-darwin-relaxed runs in its own job after sandbox=true starts running.
	if len(targets) == 0 && !cfg.aarch64DarwinRelaxed {
		return "", errors.New("at least one target must be selected")
	}

	b, err := json.Marshal(targets)
	if err != nil {
		return "", fmt.Errorf("marshal review matrix: %w", err)
	}
	return string(b), nil
}

func buildPackageMatrix(cfg config) (string, error) {
	if strings.TrimSpace(cfg.ref) == "" {
		return "", errors.New("ref must not be empty")
	}

	var pnames []string
	if err := json.Unmarshal([]byte(cfg.pnamesJSON), &pnames); err != nil {
		return "", fmt.Errorf("parse pnames JSON: %w", err)
	}
	if len(pnames) == 0 {
		return "", errors.New("pnames must contain at least one package name")
	}
	for _, pname := range pnames {
		if strings.TrimSpace(pname) == "" {
			return "", errors.New("pnames must not contain empty package names")
		}
	}

	targets := make([]targetEntry, 0, 4)
	if cfg.x86_64Linux {
		targets = append(targets, targetEntry{
			Name:      "x86_64-linux",
			Runner:    "ubuntu-26.04",
			Sandbox:   true,
			AssetName: "X64-Linux",
		})
	}
	if cfg.aarch64Linux {
		targets = append(targets, targetEntry{
			Name:      "aarch64-linux",
			Runner:    "ubuntu-26.04-arm",
			Sandbox:   true,
			AssetName: "ARM64-Linux",
		})
	}
	if cfg.aarch64Darwin {
		targets = append(targets, targetEntry{
			Name:      "aarch64-darwin (sandbox=true)",
			Runner:    "macos-26",
			Sandbox:   true,
			AssetName: "ARM64-macOS-sandbox-true",
		})
	}
	if cfg.aarch64DarwinRelaxed {
		targets = append(targets, targetEntry{
			Name:      "aarch64-darwin (sandbox=false)",
			Runner:    "macos-26",
			Sandbox:   false,
			AssetName: "ARM64-macOS-sandbox-false",
		})
	}

	if len(targets) == 0 {
		return "", errors.New("at least one target must be selected")
	}

	entries := make([]buildMatrixEntry, 0, len(targets)*len(pnames))
	for _, target := range targets {
		for _, pname := range pnames {
			rawArtifact := fmt.Sprintf("build-%s-%s-%s", pname, cfg.ref, target.AssetName)
			entries = append(entries, buildMatrixEntry{
				Name:         target.Name,
				Runner:       target.Runner,
				Sandbox:      target.Sandbox,
				AssetName:    target.AssetName,
				Pname:        pname,
				ArtifactName: sanitizeArtifactName(rawArtifact),
			})
		}
	}

	b, err := json.Marshal(entries)
	if err != nil {
		return "", fmt.Errorf("marshal build matrix: %w", err)
	}
	return string(b), nil
}

func writeOutput(path, key, value string, stdout io.Writer) error {
	if strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("output value for %q must be single-line", key)
	}
	line := fmt.Sprintf("%s=%s\n", key, value)
	if path == "" {
		_, err := io.WriteString(stdout, line)
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line)
	return err
}

func run(cfg config, stdout io.Writer) error {
	var matrixJSON string
	var err error
	switch cfg.mode {
	case "review":
		matrixJSON, err = buildReviewMatrix(cfg)
	case "build":
		matrixJSON, err = buildPackageMatrix(cfg)
	default:
		return fmt.Errorf("unsupported mode %q (expected \"review\" or \"build\")", cfg.mode)
	}
	if err != nil {
		return err
	}
	return writeOutput(cfg.githubOutput, "matrix", matrixJSON, stdout)
}

func main() {
	var cfg config
	flag.StringVar(&cfg.mode, "mode", "", `Workflow mode ("review" or "build")`)
	flag.BoolVar(&cfg.x86_64Linux, "x86_64-linux", false, "Enable x86_64-linux target")
	flag.BoolVar(&cfg.aarch64Linux, "aarch64-linux", false, "Enable aarch64-linux target")
	flag.BoolVar(&cfg.aarch64Darwin, "aarch64-darwin", false, "Enable aarch64-darwin (sandbox=true) target")
	flag.BoolVar(&cfg.aarch64DarwinRelaxed, "aarch64-darwin-relaxed", false, "Enable aarch64-darwin (sandbox=false) target")
	flag.StringVar(&cfg.prNumber, "pr-number", "", "Nixpkgs PR number (review mode)")
	flag.StringVar(&cfg.args, "args", "", "Extra nixpkgs-review args (review mode)")
	flag.StringVar(&cfg.pnamesJSON, "pnames", "", "JSON array of package names (build mode)")
	flag.StringVar(&cfg.ref, "ref", "", "Target git ref (build mode)")
	flag.StringVar(&cfg.githubOutput, "github-output", os.Getenv("GITHUB_OUTPUT"), "Path to GITHUB_OUTPUT file")
	flag.Parse()

	if err := run(cfg, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "setup-matrix: %v\n", err)
		os.Exit(1)
	}
}
