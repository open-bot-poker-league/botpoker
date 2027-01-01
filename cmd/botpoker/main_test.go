package main

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// testEnv is one test's environment for botpoker: the variables it
// sets over the process's. A variable it doesn't set is TestMain's, so a
// testEnv without BOTPOKER_HOME or BOTPOKER_SERVER gets the test home and
// the loopback server, never the coach's ~/.botpoker or the default
// server. Tests no longer change the process's environment, so a test
// with its own testEnv and home folder can run in parallel with the
// others.
type testEnv map[string]string

func (e testEnv) botpoker(args ...string) (int, string, string) { return runWith(e.getenv, args) }

func (e testEnv) getenv(k string) string {
	if v, ok := e[k]; ok {
		return v
	}
	return os.Getenv(k)
}

// botpoker runs with the process's environment: TestMain's home folder,
// shared by every test that uses it, so those tests don't run in parallel.
func botpoker(args ...string) (int, string, string) { return runWith(os.Getenv, args) }

func runWith(getenv func(string) string, args []string) (int, string, string) {
	var out, errw bytes.Buffer
	code := run(getenv, args, &out, &errw)
	cuts.Load()
	return code, out.String(), errw.String()
}

// cuts orders what a test's server did before it cut a connection, as when
// an answer is lost, before what the test does once botpoker has returned.
// An answer sent does that by itself; a connection that only closes doesn't.
var cuts atomic.Int64

// cut closes w's connection with no answer. The server's handler changes
// nothing that a test reads after it.
func cut(w http.ResponseWriter) {
	conn, _, err := w.(http.Hijacker).Hijack()
	cuts.Add(1)
	if err == nil {
		conn.Close()
	}
}

func TestAloneItPointsToTheDocs(t *testing.T) {
	for _, args := range [][]string{nil, {"help"}, {"-h"}, {"--help"}} {
		code, out, errw := botpoker(args...)
		if code != exitOK || errw != "" || !strings.Contains(out, "\nUsage: botpoker <command> [arguments]\n") || !strings.Contains(out, DocsURL) || !strings.Contains(out, DocsPath) {
			t.Fatalf("%v: %d %q %q", args, code, out, errw)
		}
	}
}

func TestAnUnknownCommandIsAUsageError(t *testing.T) {
	code, out, errw := botpoker("shrae", "bot.wasm")
	if code != exitUsage || out != "" || !strings.HasPrefix(errw, `botpoker: no command "shrae"`) || !strings.Contains(errw, DocsURL) {
		t.Fatalf("%d %q %q", code, out, errw)
	}
}

// It swaps the package's commands, so it never runs in parallel.
func TestEachCommandIsListedAndReachable(t *testing.T) {
	saved := commands
	defer func() { commands = saved }()
	var got []string
	commands = []command{
		{"starter", "mybot.wasm [--data dir]", "play the six fish", func(_ func(string) string, a []string, o, e io.Writer, _ *update) int { got = a; return 7 }},
		{"publish", "mybot.wasm", "publish it", func(_ func(string) string, a []string, o, e io.Writer, _ *update) int { return 0 }},
	}
	_, out, _ := botpoker()
	if !strings.Contains(out, "Commands:\n  botpoker starter mybot.wasm [--data dir]\n      play the six fish\n  botpoker publish mybot.wasm\n      publish it\n") {
		t.Fatalf("usage:\n%s", out)
	}
	if code, _, _ := botpoker("starter", "x.wasm", "--hands", "5"); code != 7 || strings.Join(got, " ") != "x.wasm --hands 5" {
		t.Fatalf("starter ran with %v, exit %d", got, code)
	}
}

// beginner is starter's old name: it says so on stderr and runs starter
// with the same arguments, which writes stdout as itself. The usage
// doesn't list it.
func TestBeginnerIsNowStarter(t *testing.T) {
	saved := commands
	defer func() { commands = saved }()
	var got []string
	commands = []command{{"starter", "mybot.wasm", "play the six fish", func(_ func(string) string, a []string, o, e io.Writer, _ *update) int {
		got = a
		io.WriteString(o, "out\n")
		io.WriteString(e, "err\n")
		return 7
	}}}
	code, out, errw := botpoker("beginner", "x.wasm", "--json")
	if code != 7 || strings.Join(got, " ") != "x.wasm --json" || out != "out\n" || errw != "botpoker: beginner is now starter: botpoker starter\nerr\n" {
		t.Fatalf("exit %d, ran with %v, stdout %q, stderr %q", code, got, out, errw)
	}
	if _, out, _ := botpoker(); strings.Contains(out, "beginner") {
		t.Fatalf("usage lists beginner:\n%s", out)
	}
}

// share was renamed to publish: typing it says so, exit 2, and runs
// nothing.
func TestShareWasRenamedToPublish(t *testing.T) {
	code, out, errw := botpoker("share", "mybot.wasm", "--name", "N", "--version", "1")
	if code != exitUsage || out != "" || !strings.HasPrefix(errw, "botpoker: share was renamed to publish: botpoker publish mybot.wasm") {
		t.Fatalf("%d %q %q", code, out, errw)
	}
}
