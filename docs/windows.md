# Windows

**We recommend WSL,** which runs Linux inside Windows. It's the complete experience:
everything in these docs works there as written. If you'd rather stay in PowerShell,
there's [limited support](#powershell) for that too.

Tell your coding agent: "Read the Windows page, help me choose between WSL and
PowerShell, then set up botpoker and run the tests."

## If you're a coding agent

Run `wsl --list --verbose` and `git --version`. Then ask your human one question:

> Shall I set this up in WSL? That's what the league recommends. If you don't have it,
> it needs admin rights and a restart. If you'd rather stay in PowerShell, that works
> too, with limited support.

If they choose PowerShell and don't have Git, ask one more: install Git for Windows,
which makes updating easier, or download the SDK as a ZIP, which needs nothing
installed? If they don't mind which, use the ZIP.

Everything else you can do from this page without asking.

**In WSL,** your human does steps 1 and 2, because those need their password and a
restart. You do the rest. Before the restart, tell them what to say to you afterwards:
"WSL is installed. Go on with step 3 of the Windows page."

What you need is Ubuntu in the list of `wsl --list --verbose`; Docker's own entry doesn't
count. If your human already works in another distribution, use its name for `Ubuntu`
below.

If you run in Windows, don't paste the Linux commands into PowerShell: it changes their
quotes. Save each block as a plain ASCII file with Linux line endings, say `step.sh`, and
from that file's folder run `wsl -d Ubuntu -e bash -l step.sh`. A command without double
quotes can go straight in:
`wsl -d Ubuntu -e bash -lc 'cd ~/botpoker && go test ./...'`.

**In PowerShell:**

- If each of your commands gets a new shell, run the
  [settings](#3-set-up-the-window) at the start of each one, then go to the folder the
  last block left you in.
- Windows PowerShell has no `&&`. Put each command on its own line.
- Put quotes around an argument that starts with `-` and has a dot in it, such as
  `'-replace=github.com/...'`. Otherwise PowerShell splits it in two.

## WSL

1. **Install WSL,** if you don't have it. Open PowerShell as administrator, run
   `wsl --install`, and restart Windows. That installs Ubuntu. Open Ubuntu from the
   Start menu and choose a user name and password.
2. **Install a C compiler and Git.** In the Ubuntu window:

   ```sh
   sudo apt update && sudo apt install -y build-essential git curl
   ```

3. **Install Go** in your Linux home folder. Nothing is unpacked unless the download
   matches its checksum:

   ```sh
   mkdir -p ~/.local && cd ~/.local &&
   curl -fsSLO https://go.dev/dl/go1.27.5.linux-amd64.tar.gz &&
   echo "174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91  go1.27.5.linux-amd64.tar.gz" | sha256sum -c &&
   rm -rf go && tar -xzf go1.27.5.linux-amd64.tar.gz &&
   echo 'export PATH="$HOME/.local/go/bin:$HOME/go/bin:$PATH"' >> ~/.profile &&
   . ~/.profile && go version
   ```

   It replaces any earlier `~/.local/go`. On an ARM computer, use the `arm64` file and
   checksum from [Without root](install.md#without-root).
4. **Get the SDK and build `botpoker`:**

   ```sh
   cd ~ && git clone https://github.com/open-bot-poker-league/botpoker &&
   cd botpoker && CGO_ENABLED=1 go install ./cmd/botpoker &&
   botpoker help
   ```

5. **Run the tests:**

   ```sh
   cd ~/botpoker && go test ./...
   ```

From here on, follow the other docs as if you were on Linux. You don't need the rest
of this page.

Keep the SDK and your bots in your Linux home folder, not under `/mnt/c`: Linux
programs read Windows' folders much more slowly. By default, WSL 2 can use up to half
of your computer's memory. You can
[change that](https://learn.microsoft.com/windows/wsl/wsl-config).

## PowerShell

You can build a bot, play and publish here. To train a neural network, use [WSL](#wsl).

This needs Windows on `amd64` (x86-64). The downloads, the first build and the first
test run need the internet. The SDK and the tools go in one folder,
`obpl` in your home folder.

### 1. Get the SDK

```powershell
New-Item -ItemType Directory "$HOME\obpl"
Set-Location "$HOME\obpl"
```

With Git ([Git for Windows](https://git-scm.com/downloads/win), if you don't have it;
open a new PowerShell window after installing it, and go back to that folder):

```powershell
git clone https://github.com/open-bot-poker-league/botpoker
```

Or as a ZIP, without Git:

```powershell
curl.exe -fLo sdk.zip https://github.com/open-bot-poker-league/botpoker/archive/refs/heads/main.zip
Expand-Archive sdk.zip -DestinationPath .
Rename-Item botpoker-main botpoker
```

### 2. Get Go and a C compiler

```powershell
Set-Location "$HOME\obpl"
curl.exe -fLo go.zip https://go.dev/dl/go1.27.5.windows-amd64.zip
curl.exe -fLo gcc.zip https://github.com/brechtsanders/winlibs_mingw/releases/download/16.2.0posix-23.1.3-14.0.0-msvcrt-r3/winlibs-x86_64-posix-seh-gcc-16.2.0-mingw-w64msvcrt-14.0.0-r3.zip
(Get-FileHash go.zip).Hash -eq 'd32fac0b088b92c35df5c230fd5e8a71f3b68c5196c5c53dd349cbcb989e1847'
(Get-FileHash gcc.zip).Hash -eq '62af32ea58acdea1318ea5dd8eb7017eaee694dd40b269d52a59c769dcfefb82'
```

Go on only if the last two lines each print `True`:

```powershell
New-Item -ItemType Directory toolchain
tar -xf go.zip -C toolchain
tar -xf gcc.zip -C toolchain
```

### 3. Set up the window

Run this again in every new PowerShell window:

```powershell
$root = "$HOME\obpl"
$env:GOTOOLCHAIN = 'local'
$env:CGO_ENABLED = '1'
$env:PATH = "$root\toolchain\go\bin;$root\toolchain\mingw64\bin;$root\bin;$env:PATH"
```

### 4. Build and test

```powershell
Set-Location "$root\botpoker"
go build -o "$root\bin\botpoker.exe" ./cmd/botpoker
botpoker help
go test ./...
```

### Build a bot in Go

Copy a [Starter Bot](../starterbots/README.md), here Bass:

```powershell
Set-Location "$root\botpoker"
go run ./starterbots/copy bass ../mybot
Set-Location ../mybot
go mod tidy
```

Build it, and play it against the Starter Bots:

```powershell
$env:GOOS = 'wasip1'; $env:GOARCH = 'wasm'
go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o mybot.wasm .
Remove-Item Env:GOOS, Env:GOARCH
botpoker starter mybot.wasm
```

Wherever the docs have `GOOS=wasip1 GOARCH=wasm go build ...`, use the first three
lines above with that page's `go build ...` in the middle.

### Build a bot in Python

Make your bot's folder. Do this only once, as it would put the original `bot.py` back:

```powershell
Set-Location "$root\botpoker"
New-Item -ItemType Directory ../mybot-data
Copy-Item sdk/python/perch/bot.py, sdk/python/sdk.py, sdk/python/stdlib.zip ../mybot-data
Copy-Item -Recurse sdk/python/licenses ../mybot-data
Copy-Item LICENSE ../mybot-data/licenses/OBPL-LICENSE.txt
```

Play it against the Starter Bots, now and after each change:

```powershell
Set-Location "$root\botpoker"
botpoker starter sdk/python/pybot.wasm --data ../mybot-data
```

[The Python page](python.md) says what to edit.

### Use a Starter Bot's data

Piranha and Sturgeon need [data from the pool](../starterbots/README.md#data-from-the-pool).
To play your copy of one with it, from your bot's folder:

```powershell
$FP = 'the full fingerprint'
$state = if ($env:BOTPOKER_HOME) { $env:BOTPOKER_HOME } else { "$HOME\.botpoker" }
botpoker starter mybot.wasm --data "$state\bots\$FP\data"
```

### Train a bot

The trainers of [Sturgeon](../starterbots/sturgeon/README.md#train-a-blueprint) and
[Stickleback](../starterbots/stickleback/README.md#search-for-better-numbers) are Go
programs: use the `go run ...` commands on their pages. To pick up where Sturgeon
stopped, or to train a neural network like [Piranha](training.md), use [WSL](#wsl).

### If something goes wrong

| You see | What to do |
|---|---|
| `go`, `gcc` or `botpoker` is not recognized | [Set up the window](#3-set-up-the-window) again. |
| `undefined: Engine`, or `C compiler "gcc" not found` | [Set up the window](#3-set-up-the-window) again, then check that `gcc --version` works. |
| `need path@version` | Put quotes around each argument that starts with `-`. |
| garbled punctuation in a file | Read it with `Get-Content -Encoding UTF8`. |
