---
name: release-check
description: Check a cooktuff release by hand with a real Claude Code and a real Codex. Use before or right after publishing a release, or when asked to verify that a release works with the real harnesses.
---

# Release check

The automated tests use fake harnesses. This checklist confirms that the real ones load what `sync` writes. Run it on each operating system you can.

## Steps

1. Get the release binary: run `install.sh` for the published version, or build it with `go build -o <folder>/cooktuff ./cmd/cooktuff`. Run `cooktuff version` and confirm the version.
2. Make a scratch project outside any repository: an empty folder with `git init`.
3. Add one skill: `.agents/skills/release-check-demo/SKILL.md` with frontmatter `name: release-check-demo` and a one-line `description`.
4. Run `cooktuff init`. Confirm it lists `claude-code` and `codex` as installed.
5. Run `cooktuff sync`. Confirm it prints `create .claude/skills` and that `.claude/skills` is a link to `../.agents/skills`.
6. Run `cooktuff sync` again. Confirm it prints `nothing to do`.
7. Start Claude Code in the project (`claude`), list its skills (`/skills`), and confirm `release-check-demo` is there. This proves the link works.
8. Start Codex in the project (`codex`), list its skills (`/skills`), and confirm `release-check-demo` is there.
9. Run `cooktuff doctor`. Confirm there is no `fail` line and the exit code is 0.
10. Delete the scratch project.

## If a step fails

Do not hide it. Open an issue, then add a "Known problems" entry to the release notes with:

- the step number and the command that failed,
- the operating system, and the `claude --version` or `codex --version` output,
- what was expected and what happened (copy the output),
- the issue link, and a workaround if there is one.

If step 5, 7, or 8 fails for every user of a harness, stop the release instead.
