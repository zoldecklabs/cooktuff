# Contributing

Thanks for your interest in cooktuff.

## Report a bug or propose an idea

Open an issue. A maintainer triages it and schedules it.

## Send a change

1. Pick an issue, or open one first so the change can be discussed.
2. Branch from `main`: `type/<issue-number>-short-title`.
3. Keep the pull request to one objective.
4. Run the checks:

   ```sh
   go test -race ./...
   golangci-lint run
   ```

5. Open the pull request. Start the body with `Closes #<issue-number>`.

## Pull request titles

Titles follow [Conventional Commits](https://www.conventionalcommits.org/), for example `fix: report unknown commands on stderr`. Pull requests are squash-merged, so the title becomes the commit on `main`, a line in the release notes, and the input for the next version number. A check on each pull request validates the title.

## Code conventions

See [AGENTS.md](AGENTS.md). The same rules apply to people and to coding agents.
