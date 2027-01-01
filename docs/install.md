# Install

Before you can play, you need the SDK and the botpoker program built from
it. That takes Go, a C compiler and a few minutes. This page has the
steps for Linux, macOS and Windows, with or without WSL, and for
computers where you can't install system software, which is how coding
agents usually run. Your agent can do all of it for you.

Tell your coding agent: "Follow the install page for my computer. Get the
SDK, and install Go and a C compiler if necessary. Build botpoker and run
the tests."

## What you need

Building `botpoker` needs Go 1.27.5 or later (see `go.mod`), a copy of
the SDK, and a C compiler (for cgo). Building a bot needs only Go: no C compiler
or Wasm tools. With root, use a system package manager. Without root (usual for an
AI agent), [install Go
and a compiler in your home folder](#without-root); on a Mac, see
[Without admin rights](#without-admin-rights). For native Windows,
see [Windows (native)](#windows-native).

`botpoker` builds only on Linux `amd64` and `arm64`, macOS `amd64` and
`arm64`, and Windows `amd64`.

## Get the SDK

With Git, clone it from GitHub:

```sh
git clone https://github.com/open-bot-poker-league/botpoker
```

No Git? On [the repo's page](https://github.com/open-bot-poker-league/botpoker), choose
Code, then Download ZIP, and unpack it.

You get a folder, `botpoker` from the clone or `botpoker-main` from the ZIP, with
the SDK, `botpoker`'s source, the Starter Bots and these docs. Run the
commands below from that folder.

## Linux

With root, install Go from <https://go.dev/dl/>, then a C compiler, and
[build botpoker](#build-botpoker):

| Distribution | Install a C compiler |
|---|---|
| Debian, Ubuntu | `sudo apt update && sudo apt install build-essential` |
| Fedora | `sudo dnf install gcc` |

### Without root

Go and [Zig](https://ziglang.org/) both come as archives you unpack in
your home folder, and Zig's `zig cc` is the C compiler. This needs
`curl`, `tar`, `xz` and `sha256sum`; minimal container images may lack
`xz`, which only root can add. On
Linux `amd64` (x86-64), paste this as one command; nothing is unpacked
unless both downloads match their checksums.

```sh
mkdir -p ~/.local && cd ~/.local &&
curl -fsSLO https://go.dev/dl/go1.27.5.linux-amd64.tar.gz &&
curl -fsSLO https://ziglang.org/download/0.17.1/zig-x86_64-linux-0.17.1.tar.xz &&
printf '%s  %s\n' \
  174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91 go1.27.5.linux-amd64.tar.gz \
  3581863e3cbcfd0fce0efc682ce7e9e93da96668a977791d356a26d2a7e9b17a zig-x86_64-linux-0.17.1.tar.xz |
  sha256sum -c &&
rm -rf go zig-x86_64-linux-0.17.1 &&
tar -xzf go1.27.5.linux-amd64.tar.gz &&
tar -xJf zig-x86_64-linux-0.17.1.tar.xz &&
export PATH="$HOME/.local/go/bin:$HOME/.local/zig-x86_64-linux-0.17.1:$HOME/go/bin:$PATH" &&
go version && zig version
```

It replaces any earlier `~/.local/go` and Zig 0.17.1 there.

On Linux `arm64`, use `go1.27.5.linux-arm64.tar.gz` (sha256
`6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb`) and
`zig-aarch64-linux-0.17.1.tar.xz` (sha256
`a1546d5646eb184437918d6635ca6b762a0e889eac09cef720ee7a1ed3fe7795`),
and `zig-aarch64-linux-0.17.1` in PATH. The `export` lasts for this
shell only; add the same line to `~/.profile` to keep it.

Then, in the same shell, from the SDK folder:

```sh
CGO_ENABLED=1 CC="zig cc" CGO_LDFLAGS="-lunwind" go install ./cmd/botpoker &&
botpoker help
```

`CC="zig cc"` makes Zig the C compiler for this command only.
`CGO_LDFLAGS="-lunwind"` is required: without it the link fails with
`undefined symbol: __register_frame`.

## macOS

1. **Install Go.** From <https://go.dev/dl/>, download the macOS installer (`.pkg`)
   and open it: ARM64 for Apple silicon, x86-64 for an Intel Mac. If you don't know
   which you have, `uname -m` says `arm64` or `x86_64`.
2. **Install a C compiler.** Run `xcode-select --install` in Terminal and choose Install
   in the window that opens. It can take several minutes, and brings Git too. If it says
   the tools are already installed, go on.
3. **Check both** in a new Terminal window. You need Go 1.27.5 or later:

   ```sh
   go version && cc --version
   ```

4. **[Get the SDK](#get-the-sdk)** if you haven't yet. Then, from its folder, build
   `botpoker`, and put Go's bin folder on your PATH so that you can run it from anywhere:

   ```sh
   CGO_ENABLED=1 go install ./cmd/botpoker &&
   echo 'export PATH="$HOME/go/bin:$PATH"' >> ~/.zshrc &&
   source ~/.zshrc &&
   botpoker help
   ```

These lines are for zsh, the usual shell on a Mac. If you use another shell, or
`botpoker help` isn't found, see [Build botpoker](#build-botpoker).

### Without admin rights

You can put Go in your home folder, but the C compiler must already be
there. To see if it is:

```sh
xcode-select -p && cc --version
```

If that prints a folder and a version of clang, you have one. If either
command fails, ask someone with admin rights to set up Apple's command line
tools (`xcode-select --install`).

On Apple silicon (`uname -m` says `arm64`), paste this as one command;
nothing is unpacked unless the download matches its checksum.

```sh
mkdir -p ~/.local && cd ~/.local &&
curl -fsSLO https://go.dev/dl/go1.27.5.darwin-arm64.tar.gz &&
printf '%s  %s\n' \
  fc3e42ad253316ca380b8c79650e5949a2070035240bcba14020400eef19d2b0 go1.27.5.darwin-arm64.tar.gz |
  shasum -a 256 -c &&
rm -rf go &&
tar -xzf go1.27.5.darwin-arm64.tar.gz &&
export PATH="$HOME/.local/go/bin:$HOME/go/bin:$PATH" &&
go version
```

It replaces any earlier `~/.local/go`.

On an Intel Mac (`x86_64`), change the file name to
`go1.27.5.darwin-amd64.tar.gz` in all three places, and the checksum to
`830cfc7aa9cac957f03908131bee2a0e0e5d5b22f1596e2b5dcdd8740e1ee597`. The
`export` lasts for this shell only; add the same line to `~/.zshrc` to keep
it. Then, in the same shell, go back to the SDK's folder and
[build botpoker](#build-botpoker).

## WSL

WSL runs Linux inside Windows, and `botpoker` runs there as on any Linux computer. On
Windows, training a bot needs WSL too.

1. **Install WSL,** if you don't have it. Open PowerShell as administrator, run
   `wsl --install`, and restart Windows. That installs Ubuntu. Open Ubuntu from the
   Start menu and choose a user name and password. Everything below happens in that window.
2. **Install a C compiler and Git:**

   ```sh
   sudo apt update && sudo apt install build-essential git curl
   ```

3. **Install Go** in your home folder. Nothing is unpacked unless the download matches
   its checksum:

   ```sh
   mkdir -p ~/.local && cd ~/.local &&
   curl -fsSLO https://go.dev/dl/go1.27.5.linux-amd64.tar.gz &&
   echo "174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91  go1.27.5.linux-amd64.tar.gz" | sha256sum -c &&
   rm -rf go && tar -xzf go1.27.5.linux-amd64.tar.gz &&
   echo 'export PATH="$HOME/.local/go/bin:$HOME/go/bin:$PATH"' >> ~/.profile &&
   . ~/.profile && go version
   ```

   It replaces any earlier `~/.local/go`. On an ARM computer, use the `arm64` file and
   checksum from [Without root](#without-root).
4. **Get the SDK and build `botpoker`:**

   ```sh
   cd ~ && git clone https://github.com/open-bot-poker-league/botpoker &&
   cd botpoker && CGO_ENABLED=1 go install ./cmd/botpoker &&
   botpoker help
   ```

If `botpoker help` isn't found, see [Build botpoker](#build-botpoker).

Keep the SDK and your bots in your Linux home folder, not under `/mnt/c`: Linux programs
read Windows' folders much more slowly. WSL gets half of your computer's memory unless
you [change its settings](https://learn.microsoft.com/windows/wsl/wsl-config).

## Windows (native)

On Windows `amd64` (x86-64), build `botpoker.exe` from source in
PowerShell, with portable Go 1.27.5 and WinLibs MinGW-w64 GCC 16.2.0; no
administrator rights or WSL needed.

In a folder you own, put the SDK in an `sdk-src` subfolder.
Extract the Windows amd64 ZIP from [Go](https://go.dev/dl/) and the
[WinLibs x86-64 GCC ZIP (POSIX, SEH, MSVCRT)](https://github.com/brechtsanders/winlibs_mingw/releases/tag/16.2.0posix-23.1.3-14.0.0-msvcrt-r3)
into the `toolchain` subfolder beside `sdk-src`. You should have
`toolchain\go\bin\go.exe` and `toolchain\mingw64\bin\gcc.exe`.

Open PowerShell in `sdk-src` and run:

```powershell
$root = Split-Path -Parent (Get-Location).Path
$env:GOTOOLCHAIN = 'local'
$env:CGO_ENABLED = '1'
$env:PATH = "$root\toolchain\go\bin;$root\toolchain\mingw64\bin;$env:PATH"
go version
gcc --version
New-Item -ItemType Directory -Force "$root\bin" | Out-Null
go build -o "$root\bin\botpoker.exe" ./cmd/botpoker
& "$root\bin\botpoker.exe" help
```

`botpoker.exe` is in `bin` beside `sdk-src`; call it by its full path,
as above, unless `bin` is on PATH. The PATH change lasts only for this
PowerShell session. To build a bot rather than the CLI, use the
[PowerShell Wasm build commands](go.md#on-windows).

If Windows PowerShell garbles punctuation in a run log or a Markdown
file, read it with `Get-Content -Encoding UTF8`.

## Build botpoker

With Go and a C compiler installed (Linux or WSL with root, or macOS),
from the SDK's folder:

```sh
CGO_ENABLED=1 go install ./cmd/botpoker
botpoker help
```

`go install` puts `botpoker` in Go's bin folder (`go env GOBIN`, or
`$(go env GOPATH)/bin`); add that folder to your PATH if `botpoker help`
isn't found. If the build stops with `undefined: Engine`, Go didn't find a C
compiler.

## Run the tests

The SDK comes with its own tests. To check that everything works on your
computer, run them from the SDK's folder. It takes a minute or two.

```sh
go test ./...
```

If you installed Zig instead of a C compiler, use the same settings as
the build:

```sh
CGO_ENABLED=1 CC="zig cc" CGO_LDFLAGS="-lunwind" go test ./...
```

## If a bot won't build or load

Use the whole build command from the [Go recipe](go.md#build-and-play).
Keep `-trimpath` and a relative path to the SDK: without them, your bot's
file can show your home folder and user name to anyone who downloads it.

| you see | what to do |
|---|---|
| `-buildmode=c-shared not supported on ...` | Set both `GOOS=wasip1` and `GOARCH=wasm`. |
| `the module does not export _initialize` | Build with `-buildmode=c-shared`. |
| `the module does not export bot_abi, ...` | [Register your bot](../sdk/README.md#register-your-bot), or rebuild with the current SDK. |
| `the module imports ...; a bot may import only ...` | Rebuild with the current SDK. |
| `not a valid WebAssembly module` | Use the whole build command, and check you gave `botpoker` the right file. |
| `... is not a regular file` | Your data folder holds a symlink. Copy the real file in. |
| `it stopped in the check (decision fuel: ...)` | Do less per decision, or move work into the `Register` function. |
