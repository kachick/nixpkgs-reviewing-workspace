package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckGoMod(t *testing.T) {
	t.Run("accepts dependency-free root go.mod", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "go.mod", "module example.com/test\n\ngo 1.27.4\n")
		if errs := checkGoMod(root); len(errs) != 0 {
			t.Errorf("unexpected errors: %v", errs)
		}
	})

	t.Run("rejects require, go.sum, go.work, and nested go.mod", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "go.mod", "module example.com/test\n\ngo 1.27.4\n\nrequire github.com/google/go-cmp v0.7.0\n")
		writeTestFile(t, root, "go.sum", "")
		writeTestFile(t, root, "go.work", "go 1.27.4\n")
		writeTestFile(t, root, "pkgs/foo/go.mod", "module foo\n")

		errs := checkGoMod(root)
		if len(errs) != 4 {
			t.Fatalf("expected 4 errors, got %d: %v", len(errs), errs)
		}
	})
}

func TestCheckNixVendorHash(t *testing.T) {
	t.Run("accepts vendorHash = null and non-Go packages", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "pkgs/tool/package.nix", "{ buildGo127Module }: buildGo127Module { pname = \"tool\"; vendorHash = null; }\n")
		writeTestFile(t, root, "pkgs/sh/package.nix", "{ pkgs }: pkgs.writeShellApplication { name = \"sh\"; text = \"echo hi\"; }\n")
		if errs := checkNixVendorHash(root); len(errs) != 0 {
			t.Errorf("unexpected errors: %v", errs)
		}
	})

	t.Run("rejects hashed vendorHash", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "pkgs/tool/package.nix", "{ buildGo127Module }: buildGo127Module { pname = \"tool\"; vendorHash = \"sha256-abc=\"; }\n")
		errs := checkNixVendorHash(root)
		if len(errs) != 1 {
			t.Fatalf("expected 1 error, got %v", errs)
		}
	})
}

func TestCheckWorkflows(t *testing.T) {
	t.Run("accepts clean workflow with setup-go cache false", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, ".github/workflows/ci.yml", `name: CI
jobs:
  test:
    runs-on: ubuntu-slim
    steps:
      - uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0
        with:
          go-version-file: 'go.mod'
          cache: false
      - run: |
          go run ./pkgs/setup-matrix \
            -mode review \
            -pr-number "$PR"
`)
		if errs := checkWorkflows(root); len(errs) != 0 {
			t.Errorf("unexpected errors: %v", errs)
		}
	})

	t.Run("rejects setup-go without cache false", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, ".github/workflows/ci.yml", `jobs:
  test:
    steps:
      - uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5
        with:
          go-version-file: 'go.mod'
          cache: true
`)
		errs := checkWorkflows(root)
		if len(errs) != 1 || !strings.Contains(errs[0], "cache: false") {
			t.Fatalf("expected cache: false error, got %v", errs)
		}
	})

	t.Run("rejects shell logic, IFS, arrays, inline ruby, and long blocks", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, ".github/workflows/bad.yml", `jobs:
  bad:
    steps:
      - name: conditional
        run: |
          if [ "$A" = "true" ]; then
            echo hi
          fi
      - name: array and IFS
        run: |
          items=()
          IFS=, echo "${#items[@]}"
      - name: ruby
        run: ruby -rshellwords -e 'puts 1'
      - name: too many commands
        run: |
          echo 1
          echo 2
          echo 3
          echo 4
          echo 5
          echo 6
          echo 7
`)
		errs := checkWorkflows(root)
		joined := strings.Join(errs, "\n")
		for _, want := range []string{"shell control flow", "shell array", "IFS", "inline ruby", "max 6"} {
			if !strings.Contains(joined, want) {
				t.Errorf("expected error mentioning %q, got:\n%s", want, joined)
			}
		}
	})
}
