package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoFileIsEmpty(t *testing.T) {
	c, err := Load(t.TempDir())
	if err != nil || c != (Config{}) {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestSaveAndLoad(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	want := Config{Server: "http://example.test:8790"}
	if err := Save(home, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(home)
	if err != nil || got != want {
		t.Fatalf("%+v %v", got, err)
	}
	if left, _ := filepath.Glob(filepath.Join(home, ".config-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestAnUnknownKeyIsAnError(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(Path(home), []byte("server: http://x\ncaoch: me\n"), 0o600)
	if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "caoch") {
		t.Fatalf("%v", err)
	}
	os.WriteFile(Path(home), []byte("server: [\n"), 0o600)
	if _, err := Load(home); err == nil || !strings.Contains(err.Error(), Path(home)) {
		t.Fatalf("bad yaml: %v", err)
	}
	for _, two := range []string{"server: http://x\n---\ncaoch: me\n", "server: http://x\n---\n[\n", "coach: a\n---\ncoach: b\n"} {
		os.WriteFile(Path(home), []byte(two), 0o600)
		if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "more than one YAML document") {
			t.Errorf("%q: %v", two, err)
		}
	}
	os.WriteFile(Path(home), []byte("# only a comment\n"), 0o600)
	if c, err := Load(home); err != nil || c != (Config{}) {
		t.Fatalf("a comment: %+v %v", c, err)
	}
}

func TestSet(t *testing.T) {
	var c Config
	if err := c.Set("server", "http://127.0.0.2:1/"); err != nil || c.Server != "http://127.0.0.2:1" {
		t.Fatalf("%+v %v", c, err)
	}
	if err := c.Set("coach", "Ada"); err == nil || !strings.Contains(err.Error(), "league account") || c.OldCoach != "" {
		t.Fatalf("coach: %+v %v", c, err)
	}
	for _, bad := range []string{"localhost:8790", "ftp://x", "http://", "x", "http://example.test"} {
		if err := c.Set("server", bad); err == nil || c.Server != "http://127.0.0.2:1" {
			t.Errorf("server %q: %v, now %q", bad, err, c.Server)
		}
	}
	if err := c.Set("version", "1"); err == nil || !strings.Contains(err.Error(), "(settings: server)") {
		t.Fatalf("%v", err)
	}
}

func TestServerPrecedence(t *testing.T) {
	c := Config{Server: "http://saved"}
	for _, tc := range []struct {
		flag, env string
		c         Config
		want      Value
	}{
		{"http://flag", "http://env/", c, Value{"server", "http://flag", "flag"}},
		{"", "http://env/", c, Value{"server", "http://env", "env BOTPOKER_SERVER"}},
		{"", "", c, Value{"server", "http://saved", "config"}},
		{"", "", Config{}, Value{"server", DefaultServer, "default"}},
	} {
		getenv := func(k string) string {
			if k == ServerEnv {
				return tc.env
			}
			return ""
		}
		if got := tc.c.ServerURL(tc.flag, getenv); got != tc.want {
			t.Errorf("flag %q env %q: %+v, want %+v", tc.flag, tc.env, got, tc.want)
		}
	}
}

// A config.yaml from before sign-in, naming a coach, still loads; the
// coach is ignored, and gone once the file is saved again.
func TestAnOldCoachLoadsAndIsDroppedOnSave(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(Path(home), []byte("server: http://x\ncoach: Ada\n"), 0o600)
	c, err := Load(home)
	if err != nil || c != (Config{Server: "http://x", OldCoach: "Ada"}) {
		t.Fatalf("%+v %v", c, err)
	}
	if err := Save(home, c); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(Path(home)); string(b) != "server: http://x\n" {
		t.Fatalf("saved %q", b)
	}
}

// Without a flag, $BOTPOKER_SERVER or a saved one, botpoker uses the
// league's address, and the docs that name the built-in address name
// this one.
func TestDefaultServer(t *testing.T) {
	if DefaultServer != "https://openbotpokerleague.org" {
		t.Errorf("default server %q", DefaultServer)
	}
	for _, doc := range []string{"docs/SDK.md"} {
		b, err := os.ReadFile(filepath.Join("..", "..", doc))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "`"+DefaultServer+"`") || strings.Contains(string(b), ".run.app") {
			t.Errorf("%s does not name the default server %s alone", doc, DefaultServer)
		}
	}
}

// DropOldCoach takes out a coach setting, whatever its value, and keeps
// the rest of the file, comments included (YAML may set a blank line
// before a comment); a file without one is left alone, and a file left
// with nothing is empty.
func TestDropOldCoach(t *testing.T) {
	for _, c := range []struct{ name, in, out string }{
		{"comments kept", "# my settings\nserver: http://x # the test server\ncoach: Ada\n# switch to staging later\n",
			"# my settings\nserver: http://x # the test server\n\n# switch to staging later\n"},
		{"empty value", "coach: ''\nserver: http://x\n", "server: http://x\n"},
		{"comments around it", "server: http://x\n# my old name\ncoach: Ada\n", "server: http://x\n\n# my old name\n"},
		{"comment before the next", "# name\ncoach: Ada\n# where\nserver: http://x\n", "# name\n# where\nserver: http://x\n"},
		{"only the coach", "coach: Ada\n", ""},
	} {
		home := t.TempDir()
		os.WriteFile(Path(home), []byte(c.in), 0o600)
		dropped, err := DropOldCoach(home)
		b, _ := os.ReadFile(Path(home))
		if err != nil || !dropped || string(b) != c.out {
			t.Errorf("%s: %v %v, file %q, want %q", c.name, dropped, err, b, c.out)
		}
		if c2, err := Load(home); err != nil || c2.OldCoach != "" {
			t.Errorf("%s: then loads %+v %v", c.name, c2, err)
		}
	}
	home := t.TempDir()
	in := "# kept as typed\nserver:   http://x\n"
	os.WriteFile(Path(home), []byte(in), 0o600)
	if dropped, err := DropOldCoach(home); dropped || err != nil {
		t.Fatalf("no coach: %v %v", dropped, err)
	}
	if b, _ := os.ReadFile(Path(home)); string(b) != in {
		t.Fatalf("a file without a coach was written: %q", b)
	}
	if dropped, err := DropOldCoach(t.TempDir()); dropped || err != nil {
		t.Fatalf("no file: %v %v", dropped, err)
	}
}

// A file whose other settings refer to the coach setting's value (a YAML
// alias) is left as it was, with an error: taking the setting out would
// change them.
func TestDropOldCoachKeepsAFileThatRefersToIt(t *testing.T) {
	home := t.TempDir()
	in := "coach: &old http://localhost:1234\nserver: *old\n"
	os.WriteFile(Path(home), []byte(in), 0o600)
	dropped, err := DropOldCoach(home)
	if dropped || err == nil || !strings.Contains(err.Error(), "remove the coach line by hand") {
		t.Fatalf("%v %v", dropped, err)
	}
	if b, _ := os.ReadFile(Path(home)); string(b) != in {
		t.Fatalf("file changed: %q", b)
	}
	if c, err := Load(home); err != nil || c.Server != "http://localhost:1234" {
		t.Fatalf("then loads %+v %v", c, err)
	}
}
