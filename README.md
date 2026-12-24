# academy

The [Low Level Academy](https://lowlevel.academy) command line tool. It runs a
lesson's hands-on lab on your own machine and records the result against your
account, so labs that need a real toolchain (gcc, clang, libFuzzer, AFL++,
cargo) count towards your course progress the same way the in-browser
terminal does.

It's open source (Apache 2.0) so you can read exactly what runs on your
machine, and build it yourself instead of using the download.

```
academy login                     Link this machine to your account (device code, approve in the browser)
academy status <course-id>        Course outline, progress, and which lessons have labs
academy doctor <course-id>        Check the toolchain the course needs
academy init <lab-id> [dir]       Create a workspace with the lab's starter files
academy run                       Run the lab's checks; nothing is recorded
academy submit                    Run the checks and record completion if they pass
academy shell [dir]               A recorded bash in a workspace, for labs that check commands you run
academy whoami | logout
```

`run` and `submit` exit 0 when the checks pass, 3 when they ran but failed,
and 1 when `academy` itself failed.

## What it does on your machine

- **Runs a lab's commands, after asking.** A lab's steps (for example
  `gcc -Wall -o main main.c && ./main`) come from the academy's server. Before
  running them, `academy` prints every command and asks `Run them? [y/N]`,
  once per version of a lab. `-y` skips the question; without a terminal,
  `-y` is required. Each step runs with `sh -c` in the lab's workspace
  folder, as you.
- **Sends back each step's result**: its exit code and the last 64 KB of its
  output. The server grades them; the expected results stay on the server.
- **Writes files only where you point it**: `academy init` creates the
  workspace folder with the lab's starter files and a `.academy.json`
  recording which lab it is. Downloaded lab files are checked against the
  size and SHA-256 the server lists before they're moved into place, and
  `academy` won't write through a symlink.
- **Keeps one config file**, mode 0600, holding the API URL and your login
  token: `~/.config/academy/config.json` on Linux,
  `~/Library/Application Support/academy/config.json` on macOS.
  `academy logout` revokes the token on the server and removes it.
- **Records a shell only when you ask.** `academy shell` starts your bash
  (with your `~/.bashrc`) under `script`, for labs that check the commands you
  ran, such as a GDB session. On exit the session is split into commands,
  output and exit codes in `.academy/transcript.json` in the workspace, and
  the raw recording is deleted. `run` and `submit` send the last 100 commands,
  with the last 8 KB of each one's output, only for a lab that uses the shell.
  Nothing is recorded outside `academy shell`.
- **Talks to two hosts over HTTPS**: `api.lowlevel.academy` (`/api/cli/`) and
  `lowlevel.academy/downloads/academy/` for updates. It listens on no port.
- **Updates itself**: when a newer release is out, it downloads the binary for
  your platform, checks it against the published `SHA256SUMS.txt`, and
  replaces itself. `ACADEMY_NO_UPDATE=1` turns this off.

## Install

```bash
curl -fsSL https://lowlevel.academy/install.sh | sh
```

downloads the binary for your platform, checks it against `SHA256SUMS.txt`,
and puts it in `~/.local/bin`. Releases are for Linux and macOS, amd64 and
arm64; on Windows, use the Linux build inside WSL.

Or build it yourself (Go 1.26.4 or later, no dependencies outside the
standard library):

```bash
go install github.com/lowleveltv/academy-cli@latest   # installs it as academy-cli
```

or from a checkout:

```bash
go build -o academy .
```

## Verifying a release

Releases are built by `build-release.sh` with Go 1.26.4 and are
reproducible: the same commit and Go version give byte-identical binaries and
archives. To check a download against this source, with Go 1.26.4:

```bash
git checkout <commit from VERSION.txt>
sh build-release.sh /tmp/academy-release
diff /tmp/academy-release/SHA256SUMS.txt <(curl -fsSL https://lowlevel.academy/downloads/academy/SHA256SUMS.txt)
```

## Development

```bash
go test ./...
go build -ldflags "-X main.version=dev" -o academy .
```

`ACADEMY_API_URL` points `academy` at another server, and `ACADEMY_WEB_URL`
at the web app it prints links to (both default to production).
`ACADEMY_CONFIG` overrides the config file location.

## Licence

[Apache License 2.0](LICENSE).
