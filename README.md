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

## Configuration

cooktuff reads two optional TOML files. Run `cooktuff config` to see the effective configuration and which files were read.

| File | Location | Purpose |
| --- | --- | --- |
| Global | `config.toml` in the application folder | Your defaults for every project |
| Project | `.cooktuff/config.toml` in the project | Settings for one project; can be committed |

The application folder is fixed per operating system and also holds machine memory:

- macOS: `~/Library/Application Support/cooktuff`
- Linux: `$XDG_CONFIG_HOME/cooktuff`, or `~/.config/cooktuff`
- Windows: `%AppData%\cooktuff`

Values are applied in this order: built-in defaults, global file, project file. A file only overrides the fields it sets; lists are replaced, not merged. The project file is the nearest `.cooktuff/config.toml` in the current folder or one of its parents, so commands work from any subfolder.

```toml
# Config format version. Optional; this build reads version 1.
version = 1

# Harnesses to configure: "claude-code", "codex". Default: none.
harnesses = ["claude-code", "codex"]

[memory]
# "machine": in the application folder (default).
# "repo": in the project's .cooktuff folder, so it can be committed and shared.
location = "machine"
```

An unknown field or an invalid value stops the command with a message that names the file and the field.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).
