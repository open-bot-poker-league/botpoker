package shellword

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestQuote(t *testing.T) {
	for _, c := range []struct{ word, posix, powershell string }{
		{"../mybot", "../mybot", "../mybot"},
		{"../my bot", "'../my bot'", `"../my bot"`},
		{`C:\bots\mine`, `'C:\bots\mine'`, `"C:\bots\mine"`},
		{`C:\my bots\`, `'C:\my bots\'`, `"C:\my bots/"`},
		{"bot[1]", "'bot[1]'", `"bot[1]"`},
		{"http://127.0.0.1:80", "http://127.0.0.1:80", "http://127.0.0.1:80"},
		{"a,b", "a,b", `"a,b"`},
		{"a@b", "a@b", `"a@b"`},
		{"-a.b", "-a.b", `"-a.b"`},
		{"it's", `'it'\''s'`, `"it's"`},
		{"it’s", "'it’s'", `"it’s"`},
		{"it's $5", `'it'\''s $5'`, "'it''s $5'"},
		{"it’s `5", "'it’s `5'", "'it’’s `5'"},
		{"“x”", "'“x”'", "'“x”'"},
		{"", "''", `""`},
	} {
		if got := posix(c.word); got != c.posix {
			t.Errorf("%q: %s, want %s", c.word, got, c.posix)
		}
		if got := powershell(c.word); got != c.powershell {
			t.Errorf("%q in PowerShell: %s, want %s", c.word, got, c.powershell)
		}
	}
}

// shells are those that words are quoted for, each run with one line.
var shells = []struct {
	names []string
	args  []string
	quote func(string) string
	in    func(dir, command string) string
}{
	{[]string{"sh"}, []string{"-c"}, posix, inPOSIX},
	{[]string{"powershell", "pwsh"}, []string{"-NoProfile", "-NonInteractive", "-Command"}, powershell, inPowerShell},
}

// eachShell runs f with each shell that is here: what it prints for a line, and
// how it ended. On Windows that is PowerShell alone: nothing is quoted for sh there.
func eachShell(t *testing.T, f func(t *testing.T, i int, run func(dir, line string) (string, error))) {
	for i, shell := range shells {
		t.Run(shell.names[0], func(t *testing.T) {
			if shell.names[0] == "sh" && runtime.GOOS == "windows" {
				t.Skip("not used on Windows")
			}
			for _, name := range shell.names {
				path, err := exec.LookPath(name)
				if err != nil {
					continue
				}
				f(t, i, func(dir, line string) (string, error) {
					cmd := exec.Command(path, append(slices.Clone(shell.args), line)...)
					cmd.Dir = dir
					out, err := cmd.Output()
					return strings.ReplaceAll(strings.TrimRight(string(out), "\r\n"), "\r", ""), err
				})
				return
			}
			t.Skip("no such shell here")
		})
	}
}

func TestTheShellsReadItBack(t *testing.T) {
	words := []string{"plain", `C:\bots\mine`, `\\host\a b`, "my bot", "it's a $HOME `x`", "a;b&c|d>e(f)", "-a.b:c", "-replace=github.com/a/b=../b", "a,b@c", "it’s", "‘it’s $5’ ‚‛", "“x” „y", "100%", "#x", "~", "*", "bot[1]"}
	eachShell(t, func(t *testing.T, i int, run func(dir, line string) (string, error)) {
		var quoted, want []string
		for _, w := range words {
			quoted = append(quoted, shells[i].quote(w))
			if i > 0 {
				w = strings.Trim(fmt.Sprint([]rune(w)), "[]")
			}
			want = append(want, w)
		}
		line := "printf '%s\\n' " + strings.Join(quoted, " ")
		if i > 0 { // A function gets them as a command does. They come back as numbers, as the output may have another encoding.
			line = "function f { foreach ($a in $args) { ([int[]][char[]]$a) -join ' ' } }; f " + strings.Join(quoted, " ")
		}
		if got, err := run("", line); err != nil || got != strings.Join(want, "\n") {
			t.Fatalf("%v\n%s\nread:\n%s\nwant:\n%s", err, line, got, strings.Join(want, "\n"))
		}
	})
}

// The command runs in the folder named, not in one that its name matches as a
// pattern, and not at all if the folder isn't there.
func TestIn(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{".", "bot1", "bot[1]", "it's $5"} {
		if err := errors.Join(os.MkdirAll(filepath.Join(dir, d), 0o755), os.WriteFile(filepath.Join(dir, d, "name"), []byte("in "+d), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	eachShell(t, func(t *testing.T, i int, run func(dir, line string) (string, error)) {
		for d, want := range map[string]string{"bot[1]": "in bot[1]", "it's $5": "in it's $5", "bot[2]": "", "gone": ""} {
			line := shells[i].in(d, "cat name")
			if got, err := run(dir, line); got != want || (err == nil) != (want != "") {
				t.Errorf("%s: %q, %v, want %q", line, got, err, want)
			}
		}
	})
}
