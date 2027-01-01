// Package testtier sorts the slow tests into the tier that runs them.
//
// Plain `go test ./...` is the commit tier: every test that doesn't name
// a tier, within 10 seconds. A slow test calls Push or Release first:
//
//	OBPL_TEST_TIER=push go test ./...     commit and push tiers, within 5 minutes
//	OBPL_TEST_TIER=release go test ./...  every tier, within 15 minutes
//
// A test left out says which tier runs it.
package testtier

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Main is m.Run for a test binary whose tests start it again as other
// processes, bot helpers above all: TestMain exits with what it returns.
//
// Built with -race, those processes are too, and a race in one is told on
// its own standard error, which a passing test may never show. Here it goes
// to a file, and any such file fails the package, an empty one too: it may be
// a report cut off. A test whose processes write there for another reason
// gives them a log_path of their own. Nor do they sleep for the second that a
// program built with -race takes to exit, unless GORACE, as this process was
// given it, says so: this process sleeps as ever, since it has read GORACE
// already.
//
// In a process that such a binary started, Main is only m.Run: the first one
// reads the races of them all, and one that is killed couldn't remove a folder
// of its own.
func Main(m *testing.M) int {
	const races = "obpl-races-"
	if strings.Contains(os.Getenv("GORACE"), races) {
		return m.Run()
	}
	dir, err := os.MkdirTemp("", races)
	if err != nil {
		fmt.Fprintln(os.Stderr, "no folder for the races of child processes:", err)
		return 1
	}
	defer os.RemoveAll(dir)
	os.Setenv("GORACE", "atexit_sleep_ms=0 "+os.Getenv("GORACE")+" log_path="+filepath.Join(dir, "race")) // the later of two counts
	code := m.Run()
	found, err := os.ReadDir(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "the races of child processes can't be read:", err)
		return 1
	}
	for _, f := range found {
		name := filepath.Join(dir, f.Name())
		text, err := os.ReadFile(name)
		written := "at an unknown time"
		if info, err := f.Info(); err == nil {
			written = info.ModTime().Format("15:04:05.000")
		}
		fmt.Fprintf(os.Stderr, "%s, %d bytes, last written %s:\n%s\n", f.Name(), len(text), written, text)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	if len(found) > 0 { // last, where a long report doesn't hide it
		fmt.Fprintf(os.Stderr, "FAIL: the race detector wrote, above, in %d of the processes that these tests started; a file's name ends in the process id\n", len(found))
		code = max(code, 1)
	}
	return code
}

// Env names the tier to run: unset is the commit tier.
const Env = "OBPL_TEST_TIER"

// The tiers, in order: each runs the tests of those before it.
var tiers = map[string]int{"": 0, "commit": 0, "push": 1, "release": 2}

// Push skips t unless the push or the release tier runs.
func Push(t testing.TB) { need(t, "push") }

// Release skips t unless the release tier runs.
func Release(t testing.TB) { need(t, "release") }

// apart, set, is the test that a process Apart started is for.
const apart = "OBPL_TEST_APART"

// Apart runs t in a process of its own, side by side with the other tests, and
// says whether that is done: t then returns at once.
//
//	if testtier.Apart(t) {
//		return
//	}
//
// It is for a test that can't share this process, as it changes a package's
// variables, say, or looks for the process's children, and that takes too long
// to have every other test wait for it. In its own process it is false, and the
// test goes on. It comes first, or after Push or Release.
//
// -run chooses t with all its subtests, never one of them, and they aren't
// reported on their own: -v shows what the process said. A process that t
// leaves behind is told only if it still holds t's output.
func Apart(t *testing.T) bool {
	t.Helper()
	if os.Getenv(apart) == t.Name() {
		return false
	}
	t.Parallel()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+regexp.QuoteMeta(t.Name())+"$", "-test.v", "-test.count=1", "-test.timeout=10m")
	cmd.Env = append(os.Environ(), apart+"="+t.Name())
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	switch {
	case err != nil:
		t.Errorf("in a process of its own: %v\n%s", err, out)
	case bytes.Contains(out, []byte("--- SKIP: "+t.Name()+" ")):
		t.Skipf("in a process of its own:\n%s", out)
	case !bytes.Contains(out, []byte("--- PASS: "+t.Name()+" ")):
		t.Errorf("in a process of its own it didn't run:\n%s", out)
	case testing.Verbose():
		t.Logf("in a process of its own:\n%s", out)
	}
	return true
}

// Commit is whether only the commit tier runs.
func Commit() bool { return tiers[os.Getenv(Env)] == 0 }

func need(t testing.TB, tier string) {
	t.Helper()
	got, ok := tiers[os.Getenv(Env)]
	if !ok {
		t.Fatalf("%s=%q: the tiers are commit, push and release", Env, os.Getenv(Env))
	}
	if got < tiers[tier] {
		t.Skipf("the %s tier: %s=%s go test", tier, Env, tier)
	}
}

// CompileCacheEnv names the folder tests keep compiled guests in, across
// test processes and runs (arena.CacheCompiles); "off" keeps none. It
// holds machine code that tests run: name only a folder no one else can
// write to (arena.CacheCompiles uses no other).
const CompileCacheEnv = "OBPL_TEST_COMPILE_CACHE"

// CompileCache is the folder for arena.CacheCompiles: CompileCacheEnv's,
// else obpl-test-compiles in the user's cache folder; "" for none. A test
// binary whose tests compile guests calls, in its TestMain,
//
//	arena.CacheCompiles(testtier.CompileCache())
func CompileCache() string {
	switch dir := os.Getenv(CompileCacheEnv); dir {
	case "off":
		return ""
	case "":
	default:
		return dir
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "obpl-test-compiles")
}

// GuestBuildFlags are the go build flags a test builds a guest with: the
// same bytes from any folder and checkout, so that a guest compiled in
// one is taken back from the compile cache in another.
var GuestBuildFlags = []string{"-trimpath", "-buildvcs=false"}
