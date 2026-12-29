# cooktuff

A single binary that sets up a working environment for coding agents.

> Early development. Nothing is released yet.

cooktuff follows shared standards first (`AGENTS.md`, skills) and adds harness-specific configuration only where a harness needs it. Claude Code and Codex are supported first.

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

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).
