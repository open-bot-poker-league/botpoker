package state

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/testfs"
)

func open(t *testing.T) *State {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestHome(t *testing.T) {
	env := map[string]string{HomeEnv: "/somewhere/else"}
	getenv := func(k string) string { return env[k] }
	if h, err := Home(getenv); err != nil || h != "/somewhere/else" {
		t.Fatalf("with %s: %q %v", HomeEnv, h, err)
	}
	env[HomeEnv] = ""
	homeVar := "HOME" // what os.UserHomeDir reads
	if runtime.GOOS == "windows" {
		homeVar = "USERPROFILE"
	}
	home := filepath.FromSlash("/home/coach")
	t.Setenv(homeVar, home) // os.UserHomeDir reads it
	if h, err := Home(getenv); err != nil || h != filepath.Join(home, ".botpoker") {
		t.Fatalf("without: %q %v", h, err)
	}
}

func TestOpenMakesAPrivateFolderAndKeepsWhatItHolds(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "home")
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, filepath.Join(dir, "bots"), filepath.Join(dir, "runs")} {
		if fi, err := os.Stat(p); err != nil || testfs.ModeBits && fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", p, fi.Mode(), err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "bots", "kept"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "bots", "kept")); err != nil {
		t.Fatal(err)
	}
}

func TestNewRun(t *testing.T) {
	s := open(t)
	at := time.Date(2026, 12, 19, 7, 16, 5, 0, time.FixedZone("PST", -8*3600))
	var names []string
	for _, k := range []string{Beginner, Beginner, Beginner, Table} {
		r, err := s.NewRun(k, at)
		if err != nil {
			t.Fatal(err)
		}
		if r.DB != filepath.Join(r.Dir, "session.sqlite") || r.Results != filepath.Join(r.Dir, "results.json") || r.Log != filepath.Join(r.Dir, "run.log") {
			t.Fatalf("%+v", r)
		}
		if fi, err := os.Stat(r.Dir); err != nil || !fi.IsDir() {
			t.Fatal(err)
		}
		names = append(names, filepath.Base(r.Dir))
	}
	want := []string{"20261219T151605Z-starter", "20261219T151605Z-starter-2", "20261219T151605Z-starter-3", "20261219T151605Z-table"}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("%v, want %v", names, want)
		}
	}
	if _, err := s.NewRun("practice", at); err == nil {
		t.Fatal("a practice run dir")
	}
}

// A league session's folder ends in its id, and there is one of it.
func TestNewSession(t *testing.T) {
	s := open(t)
	at := time.Date(2026, 12, 19, 7, 16, 5, 0, time.UTC)
	r, err := s.NewSession("0123abcd", at)
	want := filepath.Join(s.Dir, "runs", "20261219T071605Z-league-0123abcd")
	if err != nil || r != RunIn(want) || r.DB != filepath.Join(want, "session.sqlite") {
		t.Fatalf("%v, %+v", err, r)
	}
	if fi, err := os.Stat(want); err != nil || !fi.IsDir() {
		t.Fatal(err)
	}
	if _, err := s.NewSession("0123abcd", at); err == nil {
		t.Fatal("a second folder for one session")
	}
}

func TestBotDir(t *testing.T) {
	s := open(t)
	fp := strings.Repeat("0a", 32)
	if d, err := s.BotDir(fp); err != nil || d != filepath.Join(s.Dir, "bots", fp) {
		t.Fatalf("%q %v", d, err)
	}
	for _, bad := range []string{"", "..", "../" + fp[3:], strings.ToUpper(fp), fp[:63]} {
		if d, err := s.BotDir(bad); err == nil {
			t.Errorf("%q: %q", bad, d)
		}
	}
}
