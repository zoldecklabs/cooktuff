# cooktuff

A single Go binary that sets up a working environment for coding agents (Claude Code first, Codex later). Work is tracked in GitHub issues; each epic lists its scope.

## Commands

- Build: `go build ./cmd/cooktuff`
- Test: `go test -race ./...`
- Lint and format check: `golangci-lint run`
- Format: `golangci-lint fmt`

Run test and lint before you report work as done.

## Layout

- `cmd/cooktuff`: entry point only. It calls `internal/cli` and exits with the returned code.
- `internal/`: all other code, one package per responsibility.
- `.agents/skills`: skills for this repository. `.claude/skills` is a symlink to it; edit the real files.

## Code

- Prefer the simplest code that does the job. Do not add abstractions, options, or packages for needs that do not exist yet.
- Comment why, not what. Do not add comments that restate the code. Exported identifiers get a doc comment.
- Wrap errors with context (`fmt.Errorf("read config: %w", err)`). Return errors; do not panic outside `main`.
- Standard library first. A new dependency needs a reason in the pull request.
- Functions take `io.Writer` and explicit arguments instead of reading globals, so they can be tested.
- User-facing text is plain and short. Errors go to stderr and start with `cooktuff:`.

## Tests

- Write the failing test first, then the code.
- Table-driven tests, through the package's public behavior.
- Assert every observable effect: output, exit code, files written.
- Tests that touch the filesystem use `t.TempDir()`.

## Workflow

- Every change starts from an issue.
- Branch from `main`: `type/<issue-number>-short-title`, for example `feat/12-harness-detection`.
- One objective per pull request. The body starts with `Closes #<issue-number>`.
- An issue that needs several pull requests is usually several issues: split it. If it stays one, only the last pull request says `Closes #<issue-number>`; the earlier ones say `Part of #<issue-number>`, because the first merged `Closes` closes the issue.
- The pull request title is a Conventional Commit (`feat: add harness detection`). Pull requests are squash-merged, so the title becomes the commit on `main` and drives the version number.
- Do not add AI attribution to commits or pull requests, for example `Co-Authored-By` trailers.
- To open a pull request, use the `open-pull-request` skill.
