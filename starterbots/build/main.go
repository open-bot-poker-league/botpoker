// Command build builds the six Starter Bots: each one's WebAssembly
// module, <bot>/<bot>.wasm (GOOS=wasip1, -buildmode=c-shared; see compile), and its
// data folder, <bot>/data/. A bot that reads data
// lists its files in <bot>/data.sha256 (one "<sha256>  <file>" line each,
// as sha256sum writes them); each is copied from -data/<bot>/<file> and
// kept only if its sha256 matches. Every module built is then checked as
// a six-seat bot (botcheck.Check). Run it from the module's root:
//
//	go run ./starterbots/build [-data DIR]
//
// -data defaults to $OBPL_FISH_DATA. The outputs are not in git
// (.gitignore). Exit 1 on any failure, having said which; 2 on bad
// arguments.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/botcheck"
)

// dir is the Starter Bots' directory, relative to the module's root.
const dir = "starterbots"

// bots are the six, in the order they are built.
var bots = []string{"perch", "bass", "piranha", "archerfish", "stickleback", "sturgeon"}

func main() {
	data := flag.String("data", os.Getenv("OBPL_FISH_DATA"), "where the bots' data files are: DIR/<bot>/<file> (default $OBPL_FISH_DATA)")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: go run ./starterbots/build [-data DIR]")
		os.Exit(2)
	}
	failed := false
	for _, b := range bots {
		if err := build(b, *data); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", b, err)
			failed = true
			continue
		}
		fmt.Printf("%s: %s\n", b, filepath.Join(dir, b, b+".wasm"))
	}
	if failed {
		os.Exit(1)
	}
}

// build builds bot's module, stages its data, and checks the module.
func build(bot, data string) error {
	src := filepath.Join(dir, bot)
	out := filepath.Join(src, bot+".wasm")
	if err := compile(".", src, out); err != nil {
		return err
	}
	files, err := dataFiles(filepath.Join(src, "data.sha256"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(src, "data"), 0o755); err != nil {
		return err
	}
	for name, want := range files {
		if data == "" {
			return fmt.Errorf("it reads %s: give -data (or $OBPL_FISH_DATA)", name)
		}
		if err := stage(filepath.Join(data, bot, name), filepath.Join(src, "data", name), want); err != nil {
			return err
		}
	}
	wasm, err := os.ReadFile(out)
	if err != nil {
		return err
	}
	if _, err := botcheck.Check(context.Background(), wasm); err != nil {
		return fmt.Errorf("built, but not a bot: %w", err)
	}
	return nil
}

// compile builds the bot in src, a folder under the module's root, to the
// module out (from root, if it is not absolute). A built bot is published,
// for anyone to download, so it is built with -trimpath: without it the
// module names this computer's folders, the ones the source, Go and the
// module cache are in. -buildvcs=false leaves out the git commit a
// checkout is at, and -ldflags=-buildid= Go's build ID, which changes with
// anything compiled, even if the module stays the same without it: the
// SDK's version number, say. With all three, one source and one version of
// Go build the same bytes, so the same fingerprint, from a checkout or an
// unpacked copy, in any folder, and in the next version of the SDK if
// nothing the bot uses has changed.
func compile(root, src, out string) error {
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-buildid=", "-buildmode=c-shared", "-o", out, "./"+filepath.ToSlash(src))
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build: %w", err)
	}
	return nil
}

// dataFiles reads a data.sha256 file: each data file's name and the
// sha256 it must have. A bot with no such file reads no data.
func dataFiles(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	files := map[string]string{}
	s := bufio.NewScanner(f)
	for n := 1; s.Scan(); n++ {
		sum, name, ok := strings.Cut(s.Text(), "  ")
		if !ok || len(sum) != 64 || name == "" || name != filepath.Base(name) {
			return nil, fmt.Errorf("%s:%d: want \"<sha256>  <file>\"", path, n)
		}
		files[name] = sum
	}
	return files, s.Err()
}

// stage copies src to dst, keeping dst only if its sha256 is want. A dst
// that already has it is left as it is.
func stage(src, dst, want string) error {
	if got, err := sum(dst); err == nil && got == want {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".stage-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%s: sha256 %s, want %s", src, got, want)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil { // CreateTemp made it 0600
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// sum is the hex sha256 of the file at path.
func sum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
