# cooktuff

A single binary that sets up a working environment for coding agents.

> Early development. Nothing is released yet.

cooktuff follows shared standards first (`AGENTS.md`, skills) and adds harness-specific configuration only where a harness needs it. Claude Code and Codex are supported first.

## Build from source

Requires Go 1.27.5 or later.

```sh
go build ./cmd/cooktuff
./cooktuff version
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).
