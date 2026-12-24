# Rules for AI Agents

## Reference Projects

- **General Structure**: Follow patterns in [kachick/workflows](https://github.com/kachick/workflows).

## Reporting Policy

- **Keep Original Output**: Do not modify the original `nixpkgs-review` output format. The only exception is combining the shared header across multiple platform reports to avoid duplicate text. Place custom metadata (such as the workflow run link) in the markdown footer after a horizontal rule (`---`).

## Implementation Policy

- **No Shell Logic in Workflows**: Keep `run:` steps in `.github/workflows/*.yml` to short, linear command calls for readability and testability. Do not write shell conditionals (`if`/`case`), loops (`for`/`while`), `IFS`/array handling, argument parsing, JSON/string building, or inline `ruby`/`python`/`awk` in workflow YAML; implement that logic as Go CLIs under `pkgs/` (checked by `cmd/repocheck`).
- **Zero-Dependency `go.mod` (`vendorHash = null`)**: Keep a single root `go.mod` with no third-party dependencies so all Nix Go packages stay `vendorHash = null`. Use only the Go standard library in both code and tests (do not add libraries such as `go-cmp`), and keep `actions/setup-go` at `cache: false` (checked by `cmd/repocheck`).
