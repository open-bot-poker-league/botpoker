// Command copy copies one of the Starter Bots into a new folder, as a
// Go module of its own that builds against this SDK. Run it from the
// SDK's root:
//
//	go run ./starterbots/copy [-module PATH] BOT DIR
//
// BOT is perch, bass, piranha, archerfish, stickleback or sturgeon; DIR
// is the new folder (it must not exist). The module path defaults to
// example.com/ and DIR's last element in lower case; one Go doesn't
// accept (the go command checks it) is refused before anything is
// written.
//
// What a copy changes, so that editing it changes the bot:
//
//   - imports of the bot's own packages (stickleback/strategy, say) are
//     pointed at the copy's, so the copy builds its own code, not the
//     SDK's;
//   - go.mod requires the SDK, replaced by its folder, by a relative path
//     (from DIR to this folder).
//
// A copy also holds the SDK's license, as LICENSE-OBPL: it goes with the
// bot's code, and the coach picks the license for their own.
//
// What a copy leaves out, saying so: the trainer (train/), which runs
// from the SDK; Go files and packages that use the SDK's internal
// packages, which build only inside the SDK (Perch's test against its
// Python version, say); and what go run ./starterbots/build makes, the
// built module (BOT.wasm) and the data folder (data/). Then run go mod
// tidy in DIR.
//
// Exit 0 copied; 1 failed, having said why; 2 bad arguments.
package main

import (
	"errors"
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// sdk is the SDK's module path; starterbots the bots' folder in it.
const (
	sdk         = "github.com/open-bot-poker-league/botpoker"
	starterbots = "starterbots"
)

// bots are the six.
var bots = []string{"perch", "bass", "piranha", "archerfish", "stickleback", "sturgeon"}

const usage = "usage: go run ./starterbots/copy [-module PATH] BOT DIR\n  BOT: " + "perch, bass, piranha, archerfish, stickleback or sturgeon"

func main() {
	os.Exit(run(os.Args[1:], ".", os.Stdout, os.Stderr))
}

// run copies as main does, with root the SDK's folder.
func run(args []string, root string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("copy", flag.ContinueOnError)
	fl.SetOutput(stderr)
	module := fl.String("module", "", "the copy's module path (default example.com/ and DIR's last element)")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if fl.NArg() != 2 || !slices.Contains(bots, fl.Arg(0)) || fl.Arg(1) == "" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	bot, dest := fl.Arg(0), fl.Arg(1)
	if *module == "" {
		abs, err := filepath.Abs(dest)
		if err != nil {
			fmt.Fprintln(stderr, "copy:", err)
			return 1
		}
		*module = "example.com/" + strings.ToLower(filepath.Base(abs))
		if err := checkModule(*module); err != nil {
			fmt.Fprintf(stderr, "copy: %s, from DIR's name, is not a module path Go accepts: give one with -module (example.com/mybot, say)\n", *module)
			return 1
		}
	}
	left, rel, err := copyBot(root, bot, dest, *module)
	if err != nil {
		fmt.Fprintln(stderr, "copy:", err)
		return 1
	}
	fmt.Fprintf(stdout, "copied %s to %s, module %s\n", bot, dest, *module)
	fmt.Fprintf(stdout, "  its go.mod finds the SDK at %s, relative to %s: if you move either folder, run go mod edit -replace=%s=NEW in the copy, NEW the SDK's folder from there\n", rel, dest, sdk)
	for _, l := range left {
		fmt.Fprintf(stdout, "  left out %s: %s\n", l.path, l.why)
	}
	fmt.Fprintf(stdout, "next: cd %s && go mod tidy\n", shellQuote(dest))
	return 0
}

// leftOut is a file or folder of the bot a copy doesn't hold, and why.
type leftOut struct{ path, why string }

const (
	internalWhy = "it uses the SDK's internal packages, which build only inside the SDK; run it there"
	builtWhy    = "built by go run ./starterbots/build, not source"
	trainWhy    = "the trainer: run it from the SDK, as its README says"
)

// copyBot copies root's starterbots/bot to dest as module module: what
// it left out and the SDK's folder as the copy's go.mod names it, or why
// it failed. It refuses a dest that exists.
func copyBot(root, bot, dest, module string) (left []leftOut, rel string, err error) {
	sdkMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return nil, "", fmt.Errorf("run it from the SDK's root folder: %w", err)
	}
	goVersion, err := sdkModule(sdkMod)
	if err != nil {
		return nil, "", err
	}
	license, err := os.ReadFile(filepath.Join(root, "LICENSE"))
	if err != nil {
		return nil, "", err
	}
	src := filepath.Join(root, starterbots, bot)
	// The copy goes where dest names as the coach's shell reads it: from
	// the working folder by its logical path ($PWD), with .. taken off
	// that path, not off the real folder a link leads to.
	at, err := filepath.Abs(dest)
	if err != nil {
		return nil, "", err
	}
	if _, err := os.Lstat(at); err == nil {
		return nil, "", fmt.Errorf("%s already exists: give a new folder (a copy never writes over one)", dest)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, "", err
	}
	rel, err = replacement(root, dest)
	if err != nil {
		return nil, "", err
	}
	// go.mod first, so a module path Go refuses stops the copy before it
	// writes anything.
	gomod, err := modFile(module, goVersion, rel)
	if err != nil {
		return nil, "", err
	}
	own := sdk + "/" + starterbots + "/" + bot
	var files []string // relative to src, slash-separated
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		r, _ := filepath.Rel(src, p)
		r = filepath.ToSlash(r)
		switch {
		case r == ".":
			return nil
		case d.IsDir() && r == "data":
			left = append(left, leftOut{r + "/", builtWhy})
			return filepath.SkipDir
		case d.IsDir() && r == "train":
			left = append(left, leftOut{r + "/", trainWhy})
			return filepath.SkipDir
		case d.IsDir():
			bad, err := packageUsesInternal(p)
			if err != nil {
				return err
			}
			if bad {
				left = append(left, leftOut{r + "/", internalWhy})
				return filepath.SkipDir
			}
			return nil
		case r == bot+".wasm":
			left = append(left, leftOut{r, builtWhy})
			return nil
		case !d.Type().IsRegular():
			return nil
		case strings.HasSuffix(r, "_test.go"):
			bad, err := fileUsesInternal(p)
			if err != nil {
				return err
			}
			if bad {
				left = append(left, leftOut{r, internalWhy})
				return nil
			}
		}
		files = append(files, r)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	for _, r := range files {
		b, err := os.ReadFile(filepath.Join(src, filepath.FromSlash(r)))
		if err != nil {
			return nil, "", err
		}
		if strings.HasSuffix(r, ".go") {
			b = []byte(repoint(string(b), own, module))
		}
		out := filepath.Join(at, filepath.FromSlash(r))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return nil, "", err
		}
		if err := os.WriteFile(out, b, 0o644); err != nil {
			return nil, "", err
		}
	}
	if err := os.WriteFile(filepath.Join(at, "go.mod"), gomod, 0o644); err != nil {
		return nil, "", err
	}
	if err := os.WriteFile(filepath.Join(at, "LICENSE-OBPL"), license, 0o644); err != nil {
		return nil, "", err
	}
	sort.Slice(left, func(i, j int) bool { return left[i].path < left[j].path })
	return left, rel, nil
}

// sdkModule checks that the SDK's go.mod is the SDK's: its go version.
func sdkModule(gomod []byte) (string, error) {
	var mod, goVersion string
	for _, line := range strings.Split(string(gomod), "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 2 && f[0] == "module":
			mod = f[1]
		case len(f) == 2 && f[0] == "go":
			goVersion = f[1]
		}
	}
	if mod != sdk || goVersion == "" {
		return "", fmt.Errorf("run it from the SDK's root folder (its go.mod names module %s)", sdk)
	}
	return goVersion, nil
}

// replacement is root as go.mod's replace names it from dest: relative,
// starting with ./ or ../ as Go requires of a folder. Go follows it from
// the copy's folder as the coach's shell names it, links and all, so it
// is made from the paths as given; the check that dest is not inside the
// SDK resolves links, so that no path to the SDK slips past it.
func replacement(root, dest string) (string, error) {
	realRoot, err := real(root)
	if err != nil {
		return "", err
	}
	realDest, err := real(dest)
	if err != nil {
		return "", err
	}
	if realDest == realRoot || strings.HasPrefix(realDest, realRoot+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is inside the SDK's folder: put the copy beside it (../mybot, say)", dest)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absDest, absRoot)
	if err != nil {
		return "", err
	}
	rel = filepath.ToSlash(rel)
	if !strings.HasPrefix(rel, "../") && rel != ".." {
		rel = "./" + rel
	}
	return rel, nil
}

// real is p as an absolute path with its symbolic links resolved, as
// far as it exists (a folder to be made needn't).
func real(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	rest := ""
	for {
		r, err := filepath.EvalSymlinks(abs)
		if err == nil {
			return filepath.Join(r, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return "", err
		}
		rest = filepath.Join(filepath.Base(abs), rest)
		abs = parent
	}
}

// modFile is the copy's go.mod, written by the go command (go mod edit),
// which refuses a module path Go doesn't accept and quotes a replacement
// path that needs it (one with a space, say).
func modFile(module, goVersion, rel string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "obpl-copy-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "go.mod")
	if err := os.WriteFile(file, []byte("module m\n"), 0o644); err != nil {
		return nil, err
	}
	cmd := exec.Command("go", "mod", "edit", "-module="+module, "-go="+goVersion,
		"-require="+sdk+"@v0.0.0", "-replace="+sdk+"="+rel, file)
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("go mod edit: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return os.ReadFile(file)
}

// checkModule says whether Go accepts path as a module's (go mod edit
// -module), without writing anything the copy keeps.
func checkModule(path string) error {
	_, err := modFile(path, "1.21", "../x")
	return err
}

// shellQuote is p quoted for a POSIX shell if it needs it.
func shellQuote(p string) string {
	if p != "" && strings.Trim(p, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./") == "" {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// repoint is a Go file's source with each import of the bot's own
// packages (own, or own/...) changed to the same package in module.
func repoint(src, own, module string) string {
	src = strings.ReplaceAll(src, `"`+own+"/", `"`+module+"/")
	return strings.ReplaceAll(src, `"`+own+`"`, `"`+module+`"`)
}

// packageUsesInternal says whether any Go file in dir (not below it)
// imports a package a copy can't: one of the SDK's internal packages.
// Such a package can't build outside the SDK, so it is left out whole.
func packageUsesInternal(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		bad, err := fileUsesInternal(filepath.Join(dir, e.Name()))
		if err != nil || bad {
			return bad, err
		}
	}
	return false, nil
}

// fileUsesInternal says whether the Go file imports one of the SDK's
// internal packages (its own or the Starter Bots').
func fileUsesInternal(file string) (bool, error) {
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
	if err != nil {
		return false, err
	}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return false, err
		}
		if strings.HasPrefix(p, sdk+"/") && slices.Contains(strings.Split(strings.TrimPrefix(p, sdk+"/"), "/"), "internal") {
			return true, nil
		}
	}
	return false, nil
}
