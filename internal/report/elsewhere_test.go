package report

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/testfs"
)

func TestLastName(t *testing.T) {
	for path, want := range map[string]string{
		"/home/ann/.botpoker/runs/x/session.sqlite":      "session.sqlite",
		`C:\Users\Ann B\.botpoker\runs\x\session.sqlite`: "session.sqlite",
		`C:/Users/Ann/session.sqlite`:                    "session.sqlite",
		`C:\Users/Ann\run.log`:                           "run.log",
		`\\host\share\session.sqlite`:                    "session.sqlite",
		// Nothing that leads out of the folder on either system.
		"/home/ann/..":               "",
		"/home/ann/.":                "",
		"/home/ann/":                 "",
		`/home/ann/..\..\secret`:     "",
		`/home/ann/a\session.sqlite`: "",
		"/home/ann/C:secret":         "",
		`C:\x\..`:                    "",
		`C:\x\`:                      "",
		`C:\x\file:stream`:           "",
	} {
		if got := lastName(path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

// there is where dir's file name was on a system of the other kind.
func there(name string) string {
	if runtime.GOOS == "windows" {
		return "/home/ann/.botpoker/runs/x/" + name
	}
	return `C:\Users\Ann B\.botpoker\runs\x\` + name
}

// fromElsewhere is played's run as its folder came from a system of the other kind.
func fromElsewhere(t *testing.T, dir string) Results {
	t.Helper()
	r := played(t, dir)
	r.DBPath, r.ResultsPath, r.LogPath = there("session.sqlite"), there("results.json"), there("run.log")
	for i := range r.Tables {
		r.Tables[i].HandsPath = r.DBPath
	}
	return r
}

func TestARunFromAnotherSystem(t *testing.T) {
	dir := t.TempDir()
	r := fromElsewhere(t, dir)
	if err := Write(r); err == nil || !strings.Contains(err.Error(), "another system's") {
		t.Errorf("written to a path of another system: %v", err)
	}
	here := In(dir, r)
	db := filepath.Join(dir, "session.sqlite")
	if here.DBPath != db || here.Tables[0].HandsPath != db || here.ResultsPath != filepath.Join(dir, "results.json") || here.LogPath != there("run.log") {
		t.Errorf("%+v", here)
	}
	v, err := WriteViews(context.Background(), here, dir, true)
	if err != nil || v == nil || v.Hands != 640 || v.HTML == "" {
		t.Fatalf("%+v, %v", v, err)
	}
}

// Of a run from another system only a file in its own folder is opened: not a
// link out of it, nor what the path happens to name here.
func TestARunFromAnotherSystemWithoutItsHands(t *testing.T) {
	whole := filepath.Join(t.TempDir(), "other")
	if err := os.Mkdir(whole, 0o755); err != nil {
		t.Fatal(err)
	}
	played(t, whole)
	saved, err := os.ReadFile(filepath.Join(whole, "session.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		path  string
		place func(t *testing.T, dir string)
	}{
		"gone": {there("session.sqlite"), func(*testing.T, string) {}},
		"a link": {there("session.sqlite"), func(t *testing.T, dir string) {
			testfs.Symlink(t, filepath.Join(whole, "session.sqlite"), filepath.Join(dir, "session.sqlite"))
		}},
		"the folder above": {there(".."), func(*testing.T, string) {}},
		"a name that is a path here": {there(`..\session.sqlite`), func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "session.sqlite"), saved, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		"the same path in the working folder": {there("session.sqlite"), func(t *testing.T, dir string) {
			if runtime.GOOS == "windows" {
				t.Skip("here the path would be from the drive's root")
			}
			if err := os.WriteFile(filepath.Join(dir, there("session.sqlite")), saved, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Chdir(dir)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "run")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			r := fromElsewhere(t, dir)
			remove(t, filepath.Join(dir, "session.sqlite"))
			r.DBPath = c.path
			for i := range r.Tables {
				r.Tables[i].HandsPath = c.path
			}
			c.place(t, dir)
			r = In(dir, r)
			if r.DBPath != c.path {
				t.Fatalf("it would open %s", r.DBPath)
			}
			v, err := WriteViews(context.Background(), r, dir, false)
			if err != nil || v == nil || v.Hands != 0 {
				t.Fatalf("%+v, %v", v, err)
			}
			made := " isn't in " + dir + ". The run was made on another system, where it was " + c.path
			if s := readFileString(t, v.Summary); !strings.Contains(s, "the file with its hands"+made) {
				t.Errorf("no %q in\n%s", made, s)
			}
			var b strings.Builder
			want := "SQLite: not in " + dir + ". The run was made on another system, where it was " + c.path + "\n"
			if hands(&b, r); b.String() != want {
				t.Errorf("%q, want %q", b.String(), want)
			}
		})
	}
}

// A path that is whole on no system is refused, a table's too.
func TestHandsPathsAreWhole(t *testing.T) {
	for path, ok := range map[string]bool{"/r/session.sqlite": true, `C:\r\session.sqlite`: true, "": true, "session.sqlite": false, "C:session.sqlite": false, `\r\session.sqlite`: false} {
		r := manyRuns(t.TempDir())
		r.Tables[0].HandsPath = path
		if err := r.Check(); (err == nil) != ok {
			t.Errorf("%q: %v", path, err)
		}
	}
}
