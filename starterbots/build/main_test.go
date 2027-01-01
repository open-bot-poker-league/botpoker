package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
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
