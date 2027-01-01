# Third-party software

Open Bot Poker League uses code and artwork made by others. The parts we know
of, and what each license requires, are listed here. Checked for version 0.6.2.

## In the SDK

Python is the only third-party program code in it; other companies' marks are
under [Art and fonts](#art-and-fonts). Python's license texts are in
`sdk/python/licenses/` and must stay with `pybot.wasm` and `stdlib.zip`
wherever they're copied, a published Python bot included. They are:
[CPython](sdk/python/licenses/CPython-LICENSE.txt),
[the code inside CPython](sdk/python/licenses/CPython-license.rst),
[HACL*](sdk/python/licenses/HACL-LICENSE.txt),
[wasi-libc](sdk/python/licenses/wasi-libc-LICENSE.txt) with
[its MIT license](sdk/python/licenses/wasi-libc-LICENSE-MIT.txt),
[cloudlibc](sdk/python/licenses/wasi-libc-cloudlibc-LICENSE.txt),
[musl](sdk/python/licenses/wasi-libc-musl-COPYRIGHT.txt) and
[musl-fts](sdk/python/licenses/wasi-libc-musl-fts-COPYING.txt).

| Part | In | License | Asks |
|---|---|---|---|
| CPython 3.15.3 and its standard library | both files | PSF License 2, plus the older licenses in `CPython-LICENSE.txt` | keep the license and copyright notices; say briefly what you changed, if you change it |
| Code inside CPython, such as expat and mimalloc | both files | MIT, BSD and similar, all in `CPython-license.rst` | keep the notices |
| HACL* | `pybot.wasm` | MIT | keep the notice |
| wasi-libc, with musl, cloudlibc and musl-fts | `pybot.wasm` | MIT (our choice of its three), MIT, BSD-2-Clause, BSD-3-Clause | keep the notices |

`pybot.c`, `sdk.py` and `build.py` are ours, under MIT.

## In botpoker

These aren't in the SDK. Go's runtime and standard library come with Go, and
Go fetches the rest when you build `botpoker`.
Anyone who passes on a built `botpoker` passes them on too, and needs to
include their notices.

| Module | Version | License | Used on |
|---|---|---|---|
| Go's runtime and standard library | 1.27.5 | BSD-3-Clause | all |
| `github.com/open-bot-poker-league/wasmtime-go/v48`, our copy of [`wasmtime-go`](https://github.com/bytecodealliance/wasmtime-go) | v48.0.12 | Apache-2.0 with LLVM exceptions | all |
| `go.yaml.in/yaml/v3` | v3.0.6 | MIT and Apache-2.0, with a NOTICE file | all |
| `modernc.org/sqlite` | v1.64.0 | BSD-3-Clause; SQLite itself is public domain | all |
| `modernc.org/libc` | v1.80.1 | BSD-3-Clause; includes musl and other MIT and BSD code | all |
| `modernc.org/mathutil` | v1.7.1 | BSD-3-Clause | all |
| `modernc.org/memory` | v1.12.1 | BSD-3-Clause | all |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | all |
| `golang.org/x/sys` | v0.49.0 | BSD-3-Clause | all |
| `github.com/dustin/go-humanize` | v1.1.0 | MIT | all |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause | Linux, macOS |
| `github.com/mattn/go-isatty` | v0.0.24 | MIT | Windows, macOS |
| `github.com/ncruces/go-strftime` | v1.1.0 | MIT | Windows, macOS |

**What they ask:** MIT and BSD ask you to keep the copyright notice and
license text, in the source and with a binary. BSD-3-Clause also says not to
use the authors' names to promote your product. Apache-2.0 asks for the
license text, any NOTICE file, and a note in files you changed. Its LLVM
exception waives that for code that a compiler puts into its output.

`modernc.org/sqlite` and `modernc.org/libc` each carry a
`LICENSE-3RD-PARTY.md` with the notices for the code inside them.

### Inside wasmtime

`wasmtime-go` links a prebuilt library written in Rust, made from many Rust
packages and Rust's standard library. They come under their own licenses, among
them MIT, Apache-2.0, BSD, ISC and Unicode-3.0. Our copy of `wasmtime-go` lists
the packages and has their notices, in `NOTICES.txt` and `NOTICES-rust.html`.
Once `botpoker` is built, this prints the folder they're in:

```sh
go list -m -f '{{.Dir}}' github.com/open-bot-poker-league/wasmtime-go/v48
```

We ship `botpoker` as source only. If you pass on a built `botpoker`, you need
to pass on the notices for everything in your build.

## In the Starter Bots

The compiled bots that `botpoker` downloads contain Go's runtime and standard
library (BSD-3-Clause). Bass also contains `go.yaml.in/yaml/v3`. Both ask for
their notices to go with the binary, and these are the notices for the bots in
the league's pool: [Go](third-party/go-LICENSE.txt) with
[its patent grant](third-party/go-PATENTS.txt),
[the YAML library](third-party/yaml-LICENSE.txt),
[its NOTICE file](third-party/yaml-NOTICE.txt) and
[the Apache License](third-party/Apache-2.0.txt) it's partly under.
The bots' data files are ours.

Bass's rule book is based partly on published poker articles, listed with
links at the top of `starterbots/bass/book.yaml`. It uses their ideas and some
of their numbers, in our own words.

Piranha's trainer uses PyTorch and NumPy. We don't ship either: `pip`
downloads them.

## In the server

The server program contains no third-party code except Go's runtime and
standard library (BSD-3-Clause), including the `golang.org/x` packages that
come inside it, and `go.yaml.in/yaml/v3`. Their notices are the ones listed
under [In the Starter Bots](#in-the-starter-bots).

## Art and fonts

- **Fonts:** any fonts the website uses belong to their respective owners and
  come under their own licenses. Our licenses don't cover them.
- **Card art:** none.
- **Icons:** the website's other small drawings were made for it. They're under
  the server's license, like the pages they're in.
- **Logo:** made for the league. See [LICENSING.md](LICENSING.md#art).
- **GitHub's mark:** on the home page and on the button that signs you in with
  GitHub. Both drawings are from GitHub's Octicons
  ([MIT](third-party/octicons-LICENSE.txt)). The mark is GitHub's trademark, and
  our licenses don't cover it.
- **Google's G:** used only on the button that signs you in with Google. It's
  Google's trademark, and our licenses don't cover it.
