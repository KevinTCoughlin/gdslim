# CLAUDE.md

gdslim: smaller Godot exports, proven to still work. Read `docs/design.md` first.

- `spike/`: the original measurement scripts (Python, GDScript, Node). Keep them
  runnable; the Go code replaces them stage by stage.
- Go code: `cmd/gdslim` (CLI), `internal/<stage>`. Go 1.28rc1+, `gofmt`, `go vet`,
  `golangci-lint`, table tests, `go test -fuzz` for every parser of Godot files.
- Every change: run `go test ./...` and lint locally before pushing.
- Never name competing tools or products in code, commits, PRs or docs.
- Commits: one intent each, conventional commit subjects, signed off (`-s`).
- Benchmarks: only MIT-licensed projects, license checked at the pinned commit.
