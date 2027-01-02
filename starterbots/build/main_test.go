package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// A built bot is public: its module must not name the folders of the
// computer that built it. Bass is the bot built here because it alone
// has a package from the module cache (the rule book's YAML reader), so
// its module would name all three: the source's folder, Go's and the
// module cache's.
func TestABuiltBotNamesNoFolderOfTheComputerThatBuiltIt(t *testing.T) {
	testtier.Push(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "bass.wasm")
	if err := compile(root, filepath.Join(dir, "bass"), out); err != nil {
		t.Fatal(err)
	}
	wasm, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct{ what, path string }{
		{"the source's folder", root},
		{"Go's folder (GOROOT)", goEnv(t, "GOROOT")},
		{"the module cache (GOMODCACHE)", goEnv(t, "GOMODCACHE")},
	} {
		for _, p := range asGivenAndResolved(t, f.path) {
			if n := bytes.Count(wasm, []byte(p)); n > 0 {
				t.Errorf("bass.wasm names %s, %s, %d times", f.what, p, n)
			}
		}
	}
	// Nor the commit it was built at: its bytes, and so its fingerprint,
	// would differ between a checkout and an unpacked copy of one source.
	if bytes.Contains(wasm, []byte("vcs.revision")) {
		t.Error("bass.wasm names the git commit it was built at (vcs.revision)")
	}
	// The module does name its source files, by module and not by folder;
	// were these missing, the search above would prove nothing.
	for _, want := range []string{
		"github.com/open-bot-poker-league/botpoker/starterbots/bass/",
		"go.yaml.in/yaml/",
		"runtime/proc.go",
	} {
		if !bytes.Contains(wasm, []byte(want)) {
			t.Errorf("bass.wasm does not name %s: are its file names where this test looks?", want)
		}
	}
}

// asGivenAndResolved is path, and the path it resolves to if a symlink
// is on the way: Go writes the resolved one into a module, so a search
// for path alone misses it when path goes through a symlink (on a Mac,
// /tmp and /var do).
func asGivenAndResolved(t *testing.T, path string) []string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	if resolved == path {
		return []string{path}
	}
	return []string{path, resolved}
}

// goEnv is what go env says name is; never empty.
func goEnv(t *testing.T, name string) string {
	t.Helper()
	out, err := exec.Command("go", "env", name).Output()
	v := strings.TrimSpace(string(out))
	if err != nil || v == "" {
		t.Fatalf("go env %s: %q, %v", name, v, err)
	}
	return v
}

// A Starter Bot keeps its fingerprint from one version of the SDK to the
// next unless something it uses has changed, and the command on its page
// builds the same bytes as this one. So a bot built from the SDK, with the
// same Go, is known for the published one.
func TestABotsBytesDoNotHoldTheSDKsVersion(t *testing.T) {
	testtier.Push(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	// An overlay gives the build another version without touching the source.
	version := filepath.Join(root, "sdk", "version.go")
	src, err := os.ReadFile(version)
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`const Version = "[^"]+"`)
	other := line.ReplaceAll(src, []byte(`const Version = "99.0.0"`))
	if bytes.Equal(other, src) {
		t.Fatal("no version to change in sdk/version.go")
	}
	file, overlay := filepath.Join(tmp, "version.go"), filepath.Join(tmp, "overlay.json")
	raw, err := json.Marshal(map[string]map[string]string{"Replace": {version: file}})
	if err != nil {
		t.Fatal(err)
	}
	for path, b := range map[string][]byte{file: other, overlay: raw} {
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(t *testing.T, out string, args ...string) []byte {
		t.Helper()
		cmd := exec.Command("go", args...)
		cmd.Dir, cmd.Env = root, append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, b)
		}
		wasm, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return wasm
	}
	for _, bot := range bots {
		t.Run(bot, func(t *testing.T) {
			out := filepath.Join(tmp, bot+".wasm")
			if err := compile(root, filepath.Join(dir, bot), out); err != nil {
				t.Fatal(err)
			}
			built, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			page, err := os.ReadFile(filepath.Join(root, dir, bot, "README.md"))
			if err != nil {
				t.Fatal(err)
			}
			commands := regexp.MustCompile(`(?m)^GOOS=wasip1 GOARCH=wasm go (build .*) -o \S+ (\./starterbots/`+bot+`)$`).FindAllStringSubmatch(string(page), -1)
			if len(commands) == 0 {
				t.Fatal("its page has no build command")
			}
			for i, c := range commands {
				args := append(strings.Fields(c[1]), "-o", out, c[2])
				if !bytes.Equal(run(t, out, args...), built) {
					t.Errorf("build command %d on its page builds other bytes than compile", i+1)
				}
				// The same command in another version of the SDK.
				if !bytes.Equal(run(t, out, append([]string{"build", "-overlay", overlay}, args[1:]...)...), built) {
					t.Errorf("build command %d builds other bytes in another version of the SDK", i+1)
				}
			}
		})
	}
	// With the build ID in it, a bot does change with the version: were it
	// the same here, the overlay would not have been used.
	out := filepath.Join(tmp, "stamped.wasm")
	stamped := []string{"-trimpath", "-buildvcs=false", "-buildmode=c-shared", "-o", out, "./starterbots/bass"}
	if bytes.Equal(run(t, out, append([]string{"build"}, stamped...)...), run(t, out, append([]string{"build", "-overlay", overlay}, stamped...)...)) {
		t.Error("another version of the SDK changed nothing in a bot that holds its build ID")
	}
}
