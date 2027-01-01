package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

func TestConfig(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "home")
	env := testEnv{state.HomeEnv: home, config.ServerEnv: ""}
	code, out, errw := env.botpoker("config")
	want := "server  " + config.DefaultServer + "  (default)\nfile: " + config.Path(home) + "\n"
	if code != exitOK || out != want || errw != "" {
		t.Fatalf("%d %q %q, want %q", code, out, errw, want)
	}
	code, out, _ = env.botpoker("config", "set", "server", "https://saved:1")
	if code != exitOK || out != "saved server \"https://saved:1\" to "+config.Path(home)+"\n" {
		t.Fatalf("%d %q", code, out)
	}
	file := config.Path(home)
	saved, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if code, out, errw := env.botpoker("config", "--server", "not a URL"); code != exitOK || out != "server  https://saved:1  (config)\nfile: "+file+"\n" || errw != "" {
		t.Fatalf("config --server: %d %q %q", code, out, errw)
	}
	if code, _, errw := env.botpoker("config", "set", "server", "http://replacement:1", "--server="); code != exitUsage || !strings.Contains(errw, "omit it") {
		t.Fatalf("config set --server: %d %q", code, errw)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != string(saved) {
		t.Fatalf("config changed: %q, %v", got, err)
	}
	env[config.ServerEnv] = "http://env:1"
	if _, out, _ = env.botpoker("config"); out != "server  http://env:1  (env BOTPOKER_SERVER)\nfile: "+config.Path(home)+"\n" {
		t.Fatalf("%q", out)
	}
	for _, args := range [][]string{{"config", "set", "colour", "red"}, {"config", "set", "coach", "Ada"}, {"config", "set", "server"}, {"config", "get"}} {
		if code, out, errw := env.botpoker(args...); code != exitUsage || out != "" || errw == "" {
			t.Errorf("%v: %d %q %q", args, code, out, errw)
		}
	}
	if code, out, _ := env.botpoker("config", "-h"); code != exitOK || !strings.HasPrefix(out, "usage: botpoker config") {
		t.Fatalf("-h: %d %q", code, out)
	}
	two := []byte("coach: Ada\n---\ncaoch: Bea\n")
	os.WriteFile(config.Path(home), two, 0o600)
	if code, _, errw := env.botpoker("config", "set", "server", "http://y"); code != exitUsage || !strings.Contains(errw, "more than one YAML document") {
		t.Fatalf("set over two documents: %d %q", code, errw)
	}
	if got, _ := os.ReadFile(config.Path(home)); string(got) != string(two) {
		t.Fatalf("a refused set rewrote the file: %q", got)
	}
	os.WriteFile(config.Path(home), []byte("coach: Ada\n"), 0o600)
	if code, _, errw := env.botpoker("config", "set", "server", "localhost:8790"); code != exitUsage || !strings.Contains(errw, "not an http") {
		t.Fatalf("a server with no scheme: %d %q", code, errw)
	}
	os.WriteFile(config.Path(home), []byte("nonsense: 1\n"), 0o600)
	if code, _, errw := env.botpoker("config"); code != exitUsage || !strings.Contains(errw, "nonsense") {
		t.Fatalf("a bad file: %d %q", code, errw)
	}
}

func TestLocalCommandServerHelp(t *testing.T) {
	for _, command := range []string{"config", "report", "version"} {
		code, out, errw := botpoker(command, "--server", "not a URL", "--help")
		if code != exitOK || !strings.Contains(out, "accepted but ignored") || errw != "" {
			t.Errorf("%s: %d %q %q", command, code, out, errw)
		}
	}
}
