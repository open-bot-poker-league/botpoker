"""Build pybot.wasm and stdlib.zip, the two files a Python bot runs on.

    python3 build.py [--out DIR] [--work DIR] [--cpython-tar FILE]

It downloads CPython 3.15.3's source from python.org (or uses the tarball
you give), checks its SHA-256, builds CPython for WebAssembly with CPython's
own build script, links pybot.c (beside this file) into pybot.wasm, and
packs CPython's standard library into stdlib.zip. Both land in --out
(pybot-build in the current folder unless you say otherwise); --work
holds CPython's source and build, about 1.5 GB (cpython in --out unless
you say otherwise). A second run reuses the build in --work.

You need python3, a C compiler and make (CPython first builds a Python for
your own computer), wasmtime on your PATH (the build runs the interpreter
it builds), and WASI SDK 35 with WASI_SDK_PATH set to its folder.

The same tarball and WASI SDK build the same bytes, wherever you build:
the build date is CPython's release date, source paths are left out, and
the zip's entries are sorted and dated alike. So a build of your own can
be checked against the pybot.wasm and stdlib.zip this folder ships
(file, bytes, SHA-256):

| `pybot.wasm` | 7,186,678 | `3f26c457c8aa74f415b69f63b7105704296619e4f0404c851c8c490206dce82b` |
| `stdlib.zip` | 11,367,859 | `db8eef450d8df06795fd5dc8cb3d13f41e988b005935d9fb71168589ffd36415` |

The Python Perch, with perch/bot.py, sdk.py and stdlib.zip as its data, has
this fingerprint:

    5b3f7d0fd101dc4ca1d4fbe093caa89f88fc0f478ace36c7a99449ecebe8ba28

Keep licenses/ with pybot.wasm and stdlib.zip wherever you copy them.
"""

import argparse
import hashlib
import os
import shutil
import subprocess
import sys
import tarfile
import urllib.request
import zipfile

VERSION = "3.15.3"
URL = f"https://www.python.org/ftp/python/{VERSION}/Python-{VERSION}.tar.xz"
SHA256 = "56662f9aa410e0477977b21dcda5f81884e5e0083c915e7259d2f4ccde4fb1a8"
WASI_SDK = "35."
# The newest file time in the tarball (2026-12-08 12:07:03 UTC): the date
# CPython records as its build date, so it is the same in every build.
EPOCH = 1796731623
# Folders of the standard library a bot has no use for.
SKIP = {"test", "idlelib", "tkinter", "turtledemo", "ensurepip", "__pycache__"}

HERE = os.path.dirname(os.path.abspath(__file__))


def fail(msg):
    sys.exit(f"build.py: {msg}")


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for b in iter(lambda: f.read(1 << 20), b""):
            h.update(b)
    return h.hexdigest()


def run(cmd, **kw):
    print("+", " ".join(cmd), flush=True)
    subprocess.run(cmd, check=True, **kw)


def wasi_sdk():
    path = os.environ.get("WASI_SDK_PATH")
    if not path:
        fail("set WASI_SDK_PATH to the folder of WASI SDK 35")
    try:
        with open(os.path.join(path, "VERSION")) as f:
            got = f.readline().strip()
    except OSError:
        fail(f"no VERSION file in WASI_SDK_PATH ({path}): is it a WASI SDK?")
    if not got.startswith(WASI_SDK):
        fail(f"WASI SDK {got} at {path}; this build needs WASI SDK 35")
    return path


def source(work, tar):
    """Python-3.15.3 unpacked in work, from tar or a download."""
    src = os.path.join(work, f"Python-{VERSION}")
    if os.path.isfile(os.path.join(src, "configure")):
        return src
    if tar is None:
        tar = os.path.join(work, os.path.basename(URL))
        if not os.path.isfile(tar):
            print(f"downloading {URL}", flush=True)
            urllib.request.urlretrieve(URL, tar + ".part")
            os.replace(tar + ".part", tar)
    got = sha256(tar)
    if got != SHA256:
        fail(f"{tar} has SHA-256 {got}, not CPython {VERSION}'s {SHA256}")
    with tarfile.open(tar) as t:
        t.extractall(work, filter="data")
    return src


def build_cpython(src, sdk):
    lib = os.path.join(src, "cross-build", "wasm32-wasip1", "libpython3.15.a")
    if os.path.isfile(lib):
        return
    env = dict(os.environ, WASI_SDK_PATH=sdk, SOURCE_DATE_EPOCH=str(EPOCH))
    run([sys.executable, os.path.join("Platforms", "WASI"), "build", "--quiet",
         "--", "--disable-test-modules"], cwd=src, env=env)


def link(src, sdk, out):
    b = os.path.join(src, "cross-build", "wasm32-wasip1")
    cc = [os.path.join(sdk, "bin", "clang"), "--target=wasm32-wasip1"]
    obj = os.path.join(b, "pybot.o")
    env = dict(os.environ, SOURCE_DATE_EPOCH=str(EPOCH))
    run(cc + ["-O2", "-DNDEBUG", f"-ffile-prefix-map={src}=Python-{VERSION}",
              f"-ffile-prefix-map={HERE}=.",
              "-I", os.path.join(src, "Include"), "-I", b,
              "-c", os.path.join(HERE, "pybot.c"), "-o", obj], env=env)
    hacl = sorted(os.path.join(b, "Modules", "_hacl", f)
                  for f in os.listdir(os.path.join(b, "Modules", "_hacl"))
                  if f.startswith("libHacl_") and f.endswith(".a"))
    run(cc + ["-mexec-model=reactor", "-z", "stack-size=16777216",
              "-Wl,--stack-first", "-Wl,--initial-memory=41943040",
              "-Wl,--strip-all", "-o", os.path.join(out, "pybot.wasm"), obj,
              os.path.join(b, "libpython3.15.a"), *hacl,
              os.path.join(b, "Modules", "expat", "libexpat.a"),
              "-ldl", "-lwasi-emulated-signal", "-lwasi-emulated-getpid",
              "-lwasi-emulated-process-clocks", "-lpthread", "-lm"], env=env)


def stdlib_zip(src, out):
    lib = os.path.join(src, "Lib")
    files = []
    for root, dirs, names in os.walk(lib):
        dirs[:] = [d for d in dirs if d not in SKIP]
        files += [os.path.join(root, n) for n in names if n.endswith(".py")]
    files.sort(key=lambda p: os.path.relpath(p, lib).replace(os.sep, "/"))
    # No zlib in this CPython, so the files are stored, not compressed.
    with zipfile.ZipFile(os.path.join(out, "stdlib.zip"), "w", zipfile.ZIP_STORED) as z:
        for p in files:
            info = zipfile.ZipInfo(os.path.relpath(p, lib).replace(os.sep, "/"),
                                   date_time=(2026, 12, 8, 12, 7, 2))
            info.create_system = 3
            info.external_attr = 0o644 << 16
            with open(p, "rb") as f:
                z.writestr(info, f.read())


def main():
    p = argparse.ArgumentParser(description="Build pybot.wasm and stdlib.zip.")
    p.add_argument("--out", default="pybot-build", help="where pybot.wasm and stdlib.zip go")
    p.add_argument("--work", help="CPython's source and build (default: OUT/cpython)")
    p.add_argument("--cpython-tar", help=f"Python-{VERSION}.tar.xz, if you have it")
    a = p.parse_args()
    for tool in ("wasmtime", "make"):
        if shutil.which(tool) is None:
            fail(f"{tool} is not on your PATH")
    sdk = wasi_sdk()
    out = os.path.abspath(a.out)
    work = os.path.abspath(a.work or os.path.join(out, "cpython"))
    os.makedirs(work, exist_ok=True)
    os.makedirs(out, exist_ok=True)
    src = source(work, a.cpython_tar and os.path.abspath(a.cpython_tar))
    build_cpython(src, sdk)
    link(src, sdk, out)
    stdlib_zip(src, out)
    for f in ("pybot.wasm", "stdlib.zip"):
        print(f"{os.path.join(out, f)}  sha256 {sha256(os.path.join(out, f))}")


if __name__ == "__main__":
    main()
