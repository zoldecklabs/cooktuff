---
name: open-pull-request
description: Open a pull request in this repository. Use when work on an issue is ready for review, or when asked to create, open, or prepare a pull request.
---

# Open a pull request

1. Confirm the work belongs to one issue. If it covers more than one objective, split it.
2. Confirm the branch name is `type/<issue-number>-short-title`.
3. Run `go test -race ./...` and `golangci-lint run`. Fix failures before you continue.
4. Read the full diff against `main`. Remove anything unrelated to the issue.
5. Write the title as a Conventional Commit. It becomes the commit on `main` and a line in the release notes, so describe the change for a user of the tool.
   - `feat:` new behavior, `fix:` bug fix, `docs:`, `refactor:`, `test:`, `chore:`, `ci:`.
   - Add `!` after the type for a breaking change, and explain the break in the body.
6. Fill in `.github/pull_request_template.md`:
   - `Closes #<issue-number>` on the first line. If more pull requests for the same issue will follow, write `Part of #<issue-number>` instead, so the issue stays open.
   - What changed: the behavior, not a list of files.
   - How it was checked: the commands you ran and what you observed.
   - Screenshots, recordings, or diagrams only when they help the reviewer.
7. Do not add AI attribution to the commits or the pull request.
8. Push and open the pull request only when the user asked for it.
