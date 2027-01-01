package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
)

func TestPublishWarnsBeforeReplacingABot(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ kind, path, source string }{
		{"wasm", "/home/Example Coach/", "bot.wasm"},
		{"data", `D:\Users\Example Coach\`, "nested/weights.bin"},
	} {
		t.Run(c.kind, func(t *testing.T) {
			p, _, env := setup(t)
			clean := bots(t)["six"]
			if code, out, err := env.botpoker("publish", clean, "--name", "Perch", "--version", "1.0.0"); code != exitOK {
				t.Fatalf("first publish: %d\n%s\n%s", code, out, err)
			}
			dir := t.TempDir()
			wasm := clean
			args := []string{"publish"}
			if c.kind == "wasm" {
				b, err := os.ReadFile(clean)
				if err != nil {
					t.Fatal(err)
				}
				// A custom section named "build" with a standalone path in it.
				section := []byte("\x05build\x00" + c.path + "project/main.go\x00")
				b = binary.AppendUvarint(append(b, 0), uint64(len(section)))
				wasm = filepath.Join(dir, c.source)
				if err := os.WriteFile(wasm, append(b, section...), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				name := filepath.Join(dir, filepath.FromSlash(c.source))
				if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(name, []byte("source="+c.path+`project\weights.bin`), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--data", dir)
			}
			args = append(args, wasm, "--name", "Perch", "--version", "2.0.0", "--json")
			code, out, err := env.botpoker(args...)
			var got published
			if e := json.Unmarshal([]byte(out), &got); e != nil || code != exitBot || got.Error == "" || p.posts != 1 {
				t.Fatalf("warn: exit %d, posts %d, JSON %v\n%s\n%s", code, p.posts, e, out, err)
			}
			advice := "Remove the path from the data file"
			if c.kind == "wasm" {
				advice = "If it's a Go bot, rebuild with -trimpath and use a relative replace in go.mod, to a folder beside the bot's"
			} else if strings.Contains(err, "-trimpath") {
				t.Errorf("Go build advice for a data file: %s", err)
			}
			for _, want := range []string{c.source, strings.ReplaceAll(c.path, `\`, `\\`), advice, "--anyway", "nothing was uploaded"} {
				if !strings.Contains(err, want) {
					t.Errorf("no %q in %s", want, err)
				}
			}
			code, out, err = env.botpoker(append(args, "--anyway")...)
			got = published{}
			if e := json.Unmarshal([]byte(out), &got); e != nil || code != exitOK || p.posts != 2 || len(got.RetiredBots) != 1 || got.RetiredBots[0].Version != "1.0.0" {
				t.Fatalf("override: exit %d, posts %d, JSON %v\n%s\n%s", code, p.posts, e, out, err)
			}
		})
	}
}

func TestScanHomePath(t *testing.T) {
	const chunk = 64 << 10
	// Use an absolute path outside the roots the scanner recognizes even
	// without a configured home. A real temp dir can be under C:\Users.
	custom := "/test-fixtures/custom home"
	if filepath.Separator == '\\' {
		custom = `C:\test-fixtures\custom home`
	}
	for _, c := range []struct{ text, want string }{
		{"/home/Joël/bot", "/home/Joël/"},
		{"/Users/Ada/bot", "/Users/Ada/"},
		{"/mnt/c/Users/Ada/bot", "/mnt/c/Users/Ada/"},
		{"/Z/Users/Ada/bot", "/Z/Users/Ada/"},
		{"git.example/mnt/c/Users/Ada/bot ../z/Users/Ada/bot", ""},
		{"/var/home/ada/bot", "/var/home/ada/"},
		{"/root/src", "/root/"},
		{`a="D:\\Users\\Ada\\x"`, `D:\\Users\\Ada\\`},
		{`c:/users/Ada F/x`, `c:/users/Ada F/`},
		{"github.com/example/home/guide relative/Users/ada/x ../home/ada/bot /home/", ""},
		{"from=" + custom + string(filepath.Separator) + "project", custom + string(filepath.Separator)},
		{strings.Repeat(" ", chunk-3) + "/home/ada/bot", "/home/ada/"},
	} {
		if got, err := scanHomePath(context.Background(), strings.NewReader(c.text), custom); got != c.want || err != nil {
			t.Errorf("path near end of %d bytes: got %q, %v, want %q", len(c.text), got, err, c.want)
		}
	}
	// Right after a letter or digit only this computer's own home counts, and
	// only one of two parts or more.
	short := filepath.VolumeName(custom) + string(filepath.Separator) + "app"
	at := func(home string) string { return "abc" + home + string(filepath.Separator) + "x" }
	for _, c := range []struct{ text, home, want string }{
		{at(custom), custom, custom + string(filepath.Separator)},
		{"9" + at(custom)[3:], custom, custom + string(filepath.Separator)},
		{"." + at(custom), custom, custom + string(filepath.Separator)},
		{"." + at(custom)[3:], custom, ""},
		{at("/home/ada"), custom, ""},
		{at(short), short, ""},
		{" " + at(short)[3:], short, short + string(filepath.Separator)},
	} {
		if got, err := scanHomePath(context.Background(), strings.NewReader(c.text), c.home); got != c.want || err != nil {
			t.Errorf("%q with the home %q: got %q, %v, want %q", c.text, c.home, got, err, c.want)
		}
	}
	// A relative replace of go.mod, as Go writes it into a bot, that leads
	// through this computer's own home folder.
	line := func(path string) string {
		return "dep\tgithub.com/x/sdk\tv0.0.0\n=>\t" + path + "\t(devel)\t\n"
	}
	ada := filepath.VolumeName(custom) + filepath.FromSlash("/home/ada")
	for _, c := range []struct{ text, home, want string }{
		{line("../../home/ada/botpoker"), ada, "../../home/ada/"},
		{line("./../../home/ada/./botpoker"), ada, "../../home/ada/"},
		{line("../other/../../home/ada/botpoker"), ada, "../../home/ada/"},
		{line("../../home/ada/../other/botpoker"), ada, "../../home/ada/"},
		{line("../ada/src/botpoker"), ada, "../ada/"},
		{line(`..\..\Home\Ada\botpoker`), ada, "../../Home/Ada/"},
		{line("../../home/ada"), ada, "../../home/ada/"},
		{line("../../test-fixtures/custom home/sdk"), custom, "../../test-fixtures/custom home/"},
		{line("../one") + line("../../home/ada/botpoker"), ada, "../../home/ada/"},
		{strings.Repeat(" ", chunk-len(line(""))-9) + line("../../home/ada/botpoker"), ada, "../../home/ada/"},
		{strings.Repeat(" ", chunk-len(line(""))-4) + line("../../home/adalbert/botpoker"), ada, ""},
		{line("../botpoker"), ada, ""},
		{line("../../../botpoker"), ada, ""},
		{line("../../home/adalbert/botpoker"), ada, ""},
		{line("../../home/bob/botpoker"), ada, ""},
		{line("../src/ada/botpoker"), ada, ""},
		{line("./home/ada/botpoker"), ada, ""},
		{line("home/ada/botpoker"), ada, ""}, // a module's name
		{"see ../../home/ada/guide\t../ada/x", ada, ""},
		{line("../../root/botpoker"), filepath.VolumeName(custom) + filepath.FromSlash("/root"), ""},
		{line("../../home/ada/botpoker"), "", ""},
	} {
		if got, err := scanHomePath(context.Background(), strings.NewReader(c.text), c.home); got != c.want || err != nil {
			t.Errorf("%q with the home %q: got %q, %v, want %q", strings.TrimSpace(c.text), c.home, got, err, c.want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanHomePath(ctx, strings.NewReader("/home/ada/bot"), custom); err != context.Canceled {
		t.Fatalf("cancelled scan: %v", err)
	}
}

func TestPublishWarnsAboutHiddenFiles(t *testing.T) {
	t.Parallel()
	p, _, env := setup(t)
	data := t.TempDir()
	put := func(names ...string) {
		for _, name := range names {
			name = filepath.Join(data, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	args := []string{"publish", bots(t)["six"], "--data", data, "--name", "Perch", "--version", "1.0.0"}
	put("weights.bin", "a.b/c..d", ".env")
	code, _, errw := env.botpoker(args...)
	if want := `warning: the data folder has hidden files, and they would be published: ".env". Take them out, or use --anyway if the bot needs them.` + "\n"; code != exitBot || p.posts != 0 || !strings.Contains(errw, want) {
		t.Errorf("exit %d, %d posts: %s", code, p.posts, errw)
	}
	put(".git/a", ".git/b", "x/.y/c", "x/.z", "y/.w", "z/.v")
	code, _, errw = env.botpoker(args...)
	if want := `published: ".env", ".git/a", ".git/b", "x/.y/c", "x/.z" and 2 more. Take`; code != exitBot || !strings.Contains(errw, want) {
		t.Errorf("exit %d: %s", code, errw)
	}
	if code, _, errw = env.botpoker(append(args, "--anyway")...); code != exitOK || p.posts != 1 {
		t.Errorf("--anyway: exit %d, %d posts: %s", code, p.posts, errw)
	}
	if got := hiddenFiles([]fingerprint.File{{Path: "weights.bin"}, {Path: "a.b/c..d"}}); got != "" {
		t.Errorf("no hidden file: %s", got)
	}
}
