package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/shellword"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// root is the SDK's root, from this package's folder.
const root = "../.."

// A copy holds the bot's source with its own packages' imports pointed
// at the copy, a go.mod that replaces the SDK by a relative path, and
// leaves out (saying so) what builds only in the SDK or isn't source.
func TestACopy(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "my bots", "mine") // a name to quote
	if err := os.Mkdir(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	var out, errw bytes.Buffer
	if code := run([]string{"stickleback", dest}, root, &out, &errw); code != 0 {
		t.Fatalf("exit %d: %s", code, errw.String())
	}
	gomod, err := os.ReadFile(filepath.Join(dest, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	_, rel, ok := strings.Cut(string(gomod), "replace github.com/open-bot-poker-league/botpoker => ")
	rel = strings.TrimSuffix(rel, "\n")
	if !strings.HasPrefix(string(gomod), "module example.com/mine\n") || !ok || !strings.HasPrefix(rel, "../") {
		t.Fatalf("go.mod:\n%s", gomod)
	}
	// The replacement is the SDK, from the copy (both with links
	// resolved: the SDK's path may run through one).
	want, err := filepath.EvalSymlinks(mustAbs(t, root))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := filepath.EvalSymlinks(filepath.Join(dest, filepath.FromSlash(rel))); err != nil || got != want {
		t.Fatalf("replace %s is %s, want %s (%v)", rel, got, want, err)
	}
	wasm, err := os.ReadFile(filepath.Join(dest, "wasm.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wasm), `"example.com/mine/strategy"`) || strings.Contains(string(wasm), "starterbots/stickleback") {
		t.Fatalf("wasm.go imports:\n%s", wasm)
	}
	for _, f := range []string{"strategy/stickleback.go", "genome.json", "README.md", "main.go"} {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(f))); err != nil {
			t.Errorf("not copied: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "train")); !os.IsNotExist(err) {
		t.Errorf("train/ copied: %v", err)
	}
	// Our license goes with our code, under a name that leaves the coach's
	// own bot without one until they pick it.
	ours, err := os.ReadFile(filepath.Join(root, "LICENSE"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "LICENSE-OBPL")); err != nil || !bytes.Equal(got, ours) {
		t.Errorf("LICENSE-OBPL isn't the SDK's LICENSE: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "LICENSE")); !os.IsNotExist(err) {
		t.Errorf("the copy has a LICENSE: %v", err)
	}
	if !strings.Contains(out.String(), "left out train/: the trainer") || !strings.Contains(out.String(), "finds the SDK at "+rel+",") {
		t.Errorf("printed:\n%s", out.String())
	}
	// PowerShell splits a word that starts with a dash at a dot.
	for _, want := range []string{"run go mod edit \"-replace=" + sdk + "=NEW\" in the copy", "\nnext: " + shellword.In(dest, "go mod tidy") + "\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in what it printed:\n%s", want, out.String())
		}
	}
}

// Perch's test against its Python version, and its TestMain that caches
// the tests' compiles, use the SDK's internal packages: the copy leaves
// them out, and keeps the bot's own tests.
func TestACopyLeavesOutWhatUsesInternalPackages(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "p")
	left, _, err := copyBot(root, "perch", dest, "example.com/p")
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 2 || left[0].path != "main_test.go" || left[1].path != "python_test.go" || left[0].why != internalWhy || left[1].why != internalWhy {
		t.Fatalf("left out %v", left)
	}
	if _, err := os.Stat(filepath.Join(dest, "perch_test.go")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "python_test.go")); !os.IsNotExist(err) {
		t.Fatalf("python_test.go copied: %v", err)
	}
}

// It refuses a folder that exists, even empty, one inside the SDK, no
// folder, a module path Go doesn't accept (from -module or DIR's name),
// writing nothing, a bot
// that isn't one of the six, and a folder that isn't the SDK's root.
func TestACopyIsRefused(t *testing.T) {
	inside := filepath.Join(root, "mybot")
	if _, err := os.Stat(inside); !os.IsNotExist(err) {
		t.Fatalf("%s is there before the test: %v", inside, err)
	}
	// A broken copy could make it: don't leave it in the SDK.
	t.Cleanup(func() { os.RemoveAll(inside) })
	full := t.TempDir()
	gone := t.TempDir() // refused copies' parent: stays empty
	// The SDK by another path.
	link := filepath.Join(t.TempDir(), "sdk")
	abs, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(abs, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if err := os.WriteFile(filepath.Join(full, "x"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		root string
		code int
		says string
	}{
		{[]string{"perch", full}, root, 1, "already exists"},
		{[]string{"perch", t.TempDir()}, root, 1, "already exists"},
		{[]string{"perch", filepath.Join(root, "mybot")}, root, 1, "inside the SDK's folder"},
		{[]string{"perch", filepath.Join(link, "mybot")}, root, 1, "inside the SDK's folder"},
		{[]string{"build", filepath.Join(t.TempDir(), "b")}, root, 2, "usage"},
		{[]string{"perch"}, root, 2, "usage"},
		{[]string{"perch", filepath.Join(t.TempDir(), "c")}, t.TempDir(), 1, "SDK's root folder"},
		{[]string{"perch", ""}, root, 2, "usage"},
		{[]string{"perch", filepath.Join(gone, "My Bot")}, root, 1, "not a module path Go accepts: give one with -module"},
		{[]string{"-module", `bad"path`, "perch", filepath.Join(gone, "q")}, root, 1, "invalid -module"},
		{[]string{"-module", "example.com/a b", "perch", filepath.Join(gone, "q")}, root, 1, "invalid -module"},
	} {
		var out, errw bytes.Buffer
		if code := run(c.args, c.root, &out, &errw); code != c.code || !strings.Contains(errw.String(), c.says) {
			t.Errorf("%v: exit %d: %s", c.args, code, errw.String())
		}
	}
	if _, err := os.Stat(filepath.Join(root, "mybot")); !os.IsNotExist(err) {
		t.Errorf("made a folder in the SDK: %v", err)
	}
	if entries, err := os.ReadDir(gone); err != nil || len(entries) != 0 {
		t.Errorf("a refused copy wrote %v (%v)", entries, err)
	}
}

// Only the bot's own import paths change: the SDK's other packages and
// a longer name sharing the prefix stay.
func TestRepoint(t *testing.T) {
	own := "github.com/open-bot-poker-league/botpoker/starterbots/stickleback"
	src := `import (
	"github.com/open-bot-poker-league/botpoker/starterbots/stickleback/strategy"
	"github.com/open-bot-poker-league/botpoker/starterbots/sticklebackx/other"
	"github.com/open-bot-poker-league/botpoker/sdk"
)`
	want := `import (
	"example.com/m/strategy"
	"github.com/open-bot-poker-league/botpoker/starterbots/sticklebackx/other"
	"github.com/open-bot-poker-league/botpoker/sdk"
)`
	if got := repoint(src, own, "example.com/m"); got != want {
		t.Fatalf("%s", got)
	}
}

func mustAbs(t *testing.T, p string) string {
	t.Helper()
	a, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// The recipe, offline (GOPROXY=off): a copy's go mod tidy resolves
// through the replacement and the module cache alone, its tests pass,
// and it builds a bot. Bass needs a module beyond the SDK's own
// packages (YAML); Stickleback has a package of its own.
func TestACopyBuildsOffline(t *testing.T) {
	testtier.Push(t)
	for _, bot := range []string{"bass", "stickleback"} {
		t.Run(bot, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "my"+bot)
			offline(t, bot, dest, root)
		})
	}
	// Through links, from the copy's folder as the shell names it.
	t.Run("links", func(t *testing.T) {
		q := links(t)
		offline(t, "bass", filepath.Join(q, "link", "mine"), ".")
	})
}

// offline copies bot to dest from root, then runs the recipe in dest
// with GOPROXY=off.
func offline(t *testing.T, bot, dest, root string) {
	t.Helper()
	var out, errw bytes.Buffer
	if code := run([]string{bot, dest}, root, &out, &errw); code != 0 {
		t.Fatalf("exit %d: %s", code, errw.String())
	}
	env := append(os.Environ(), "GOPROXY=off", "GOFLAGS=", "GOWORK=off")
	for _, args := range [][]string{
		{"mod", "tidy"},
		{"vet", "./..."},
		{"test", "-count=1", "./..."},
		{"build", "-trimpath", "-buildvcs=false", "-ldflags=-buildid=", "-buildmode=c-shared", "-o", "bot.wasm", "."},
	} {
		cmd := exec.Command("go", args...)
		cmd.Dir, cmd.Env = dest, append(env, "PWD="+dest)
		if args[0] == "build" {
			cmd.Env = append(cmd.Env, "GOOS=wasip1", "GOARCH=wasm")
		}
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, b)
		}
	}
}

// links lays out, in a new folder Q, the SDK as "Q/SDK checkout" (a link
// to it, with a space in its name) and Q/link, a link to the deeper
// folder Q/a/b/c, and makes Q/SDK checkout the working folder by its
// logical path, as a shell's cd does. It returns Q.
func links(t *testing.T) string {
	t.Helper()
	q := t.TempDir()
	if err := os.MkdirAll(filepath.Join(q, "a", "b", "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mustAbs(t, root), filepath.Join(q, "SDK checkout")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if err := os.Symlink(filepath.Join(q, "a", "b", "c"), filepath.Join(q, "link")); err != nil {
		t.Fatal(err)
	}
	// .. from the SDK's real folder is not Q: a copy that took it so
	// would write here. Make sure it doesn't, and doesn't stay.
	real, err := filepath.EvalSymlinks(mustAbs(t, root))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"link", "mine"} {
		stray := filepath.Join(filepath.Dir(real), p)
		if _, err := os.Lstat(stray); !os.IsNotExist(err) {
			t.Fatalf("%s is there before the test: %v", stray, err)
		}
		t.Cleanup(func() {
			if _, err := os.Lstat(stray); !os.IsNotExist(err) {
				t.Errorf("wrote %s", stray)
				os.RemoveAll(stray)
			}
		})
	}
	t.Chdir(filepath.Join(q, "SDK checkout")) // sets $PWD too
	return q
}

// Through links, the copy lands where the shell's cd finds it, and its
// replacement leads to the SDK from there: Go follows it from the copy's
// folder as named, links and all. A path with a space is quoted.
func TestACopyThroughLinks(t *testing.T) {
	q := links(t)
	for _, c := range []struct{ dest, rel string }{
		{"../mine", "../SDK checkout"},
		{"../link/mine", "../../SDK checkout"},
	} {
		var out, errw bytes.Buffer
		if code := run([]string{"perch", c.dest}, ".", &out, &errw); code != 0 {
			t.Fatalf("%s: exit %d: %s", c.dest, code, errw.String())
		}
		at := filepath.Join(q, filepath.FromSlash(strings.TrimPrefix(c.dest, "../")))
		gomod, err := os.ReadFile(filepath.Join(at, "go.mod"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(gomod), "=> \""+c.rel+"\"\n") {
			t.Errorf("%s: go.mod:\n%s", c.dest, gomod)
		}
		if got := filepath.Join(at, filepath.FromSlash(c.rel)); got != filepath.Join(q, "SDK checkout") {
			t.Errorf("%s: replace leads to %s", c.dest, got)
		}
	}
}
