# cooktuff

A single binary that sets up a working environment for coding agents.

> Early development. Nothing is released yet.

cooktuff follows shared standards first (`AGENTS.md`, skills) and adds harness-specific configuration only where a harness needs it. Claude Code is supported first; Codex is planned.

## Install

Releases are on the [releases page](https://github.com/zoldecklabs/cooktuff/releases).

### Install script (Linux and macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/zoldecklabs/cooktuff/main/install.sh | sh
```

The script downloads the latest release for your platform, verifies its checksum, and installs the binary to `$HOME/.local/bin`. Set `COOKTUFF_INSTALL_DIR` to install somewhere else:

```sh
curl -fsSL https://raw.githubusercontent.com/zoldecklabs/cooktuff/main/install.sh | COOKTUFF_INSTALL_DIR=/usr/local/bin sh
```

### With Go

If you have Go 1.27.5 or later:

```sh
go install github.com/zoldecklabs/cooktuff/cmd/cooktuff@latest
```

### Direct download

Download the archive for your platform from the [latest release](https://github.com/zoldecklabs/cooktuff/releases/latest), check it against `checksums.txt`, and put the `cooktuff` binary in a directory on your `PATH`.

| Platform | Archive |
| --- | --- |
| Linux x86_64 | `cooktuff_linux_amd64.tar.gz` |
| Linux arm64 | `cooktuff_linux_arm64.tar.gz` |
| macOS Intel | `cooktuff_darwin_amd64.tar.gz` |
| macOS Apple silicon | `cooktuff_darwin_arm64.tar.gz` |
| Windows x86_64 | `cooktuff_windows_amd64.zip` |
| Windows arm64 | `cooktuff_windows_arm64.zip` |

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
