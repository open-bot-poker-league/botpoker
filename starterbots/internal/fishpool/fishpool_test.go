package fishpool

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/cachework"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testsqlite"
)

func TestFromDirAndPick(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"perch/perch.wasm", "piranha/piranha.wasm", "piranha/data/piranha.bin", "notabot/readme.txt"} {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	all, err := FromDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Name != "perch" || all[0].Data != "" || all[1].Data != filepath.Join(dir, "piranha", "data") {
		t.Fatalf("%+v", all)
	}
	got, err := Pick(all, []string{"Piranha", "PERCH"})
	if err != nil || len(got) != 2 || got[0].Name != "piranha" || got[1].Name != "perch" {
		t.Fatalf("%+v %v", got, err)
	}
	_, err = Pick(all, []string{"Perch", "Bass", "Sturgeon"})
	if err == nil || !strings.Contains(err.Error(), "Bass, Sturgeon") || !strings.Contains(err.Error(), "perch, piranha") {
		t.Fatalf("want an error naming Bass and Sturgeon and what there is: %v", err)
	}
	if _, err := Pick([]Fish{{Name: "Eve\x1b[2J"}}, []string{"Bass"}); err == nil || !strings.Contains(err.Error(), `Eve\x1b[2J`) {
		t.Fatalf("a server's name as it is: %q", err)
	}
	if _, err := Pick(all, []string{"Eve\x1b[2J"}); err == nil || !strings.Contains(err.Error(), `Eve\x1b[2J`) {
		t.Fatalf("a checkpoint's name as it is: %q", err)
	}
	found, err := Find(context.Background(), []string{"piranha"}, dir, "", nil)
	if err != nil || len(found) != 1 || found[0].Wasm != filepath.Join(dir, "piranha", "piranha.wasm") {
		t.Fatalf("Find from a folder: %+v %v", found, err)
	}
	if _, err := Find(context.Background(), []string{"bass"}, dir, "", nil); err == nil || !strings.Contains(err.Error(), "bass") {
		t.Fatalf("Find of a missing fish: %v", err)
	}
	if _, err := FromDir(filepath.Join(dir, "notabot")); err == nil || !strings.Contains(err.Error(), "starterbots/build") {
		t.Fatalf("an empty folder: %v", err)
	}
}

func TestFromServerClaimsHomeOnlyForDownloads(t *testing.T) {
	const contents = "synthetic module"
	home := t.TempDir()
	st, err := state.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "fixture.wasm")
	if err := os.WriteFile(src, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	print, err := fingerprint.Dir(src, "")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := st.BotDir(print.Hex)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	cached := filepath.Join(dir, "bot.wasm")
	if err := os.WriteFile(cached, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/pool" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]client.Entry{
			{Name: "Fixture", Version: "1", Fingerprint: print.Hex, WasmBytes: int64(len(contents)), Beginner: true},
			{Name: "Missing", Version: "1", Fingerprint: missing, WasmBytes: 1, Beginner: true},
		})
	}))
	defer server.Close()
	getenv := func(key string) string {
		if key == state.HomeEnv {
			return home
		}
		return ""
	}
	unlock, err := state.LockRun(home, true)
	if err != nil {
		t.Fatal(err)
	}
	work, err := cachework.New(filepath.Dir(dir))
	if err != nil {
		_ = unlock()
		t.Fatal(err)
	}
	getCached := func(t *testing.T) {
		t.Helper()
		fish, err := FromServer(t.Context(), server.URL, []string{"Fixture"}, getenv)
		if err != nil || len(fish) != 1 || fish[0].Wasm != cached {
			t.Fatalf("cache hit: %+v, %v", fish, err)
		}
	}
	t.Run("cached while playing", getCached)
	_, err = FromServer(t.Context(), server.URL, nil, getenv)
	if releaseErr := unlock(); releaseErr != nil {
		t.Fatal(releaseErr)
	}
	if !errors.Is(err, sessiondb.ErrLocked) {
		t.Fatalf("missing bot: %v", err)
	}
	if _, err := os.Stat(work); err != nil {
		t.Fatalf("live work touched: %v", err)
	}
	if left, err := os.ReadDir(filepath.Dir(dir)); err != nil || len(left) != 2 {
		t.Fatalf("expected only the original bot and live work: %v, %v", left, err)
	}
}

// A download holds the home folder to its last byte, wherever in the list the
// missing bot is: one that is here already after it doesn't make the set whole.
func TestFromServerHoldsHomeWhileItDownloads(t *testing.T) {
	home := t.TempDir()
	src := t.TempDir()
	var entries []client.Entry
	files := map[string]string{}
	for _, name := range []string{"Away", "Here"} {
		p := filepath.Join(src, name)
		if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		print, err := fingerprint.Dir(p, "")
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, client.Entry{Name: name, Version: "1", Fingerprint: print.Hex, WasmBytes: int64(len(name)), Beginner: true})
		files["/v1/bots/"+print.Hex+"/wasm"] = name
		files["/v1/bots/"+print.Hex+"/data.tar"] = string(make([]byte, 1024)) // an empty tar
	}
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/pool" {
			_ = json.NewEncoder(w).Encode(entries)
			return
		}
		asked = append(asked, r.URL.Path)
		if !testsqlite.Locked(t, home) {
			t.Errorf("%s: another command could take the home folder", r.URL.Path)
		}
		_, _ = w.Write([]byte(files[r.URL.Path]))
	}))
	defer server.Close()
	getenv := func(key string) string {
		if key == state.HomeEnv {
			return home
		}
		return ""
	}
	for i, names := range [][]string{{"Here"}, {"Away", "Here"}} {
		asked = nil
		fish, err := FromServer(t.Context(), server.URL, names, getenv)
		if err != nil || len(fish) != len(names) {
			t.Fatalf("%v: %+v, %v", names, fish, err)
		}
		for j, f := range fish {
			if b, err := os.ReadFile(f.Wasm); err != nil || string(b) != names[j] {
				t.Errorf("%v: %s holds %q, %v", names, names[j], b, err)
			}
		}
		if want := "/v1/bots/" + entries[1-i].Fingerprint + "/"; len(asked) != 2 || !strings.HasPrefix(asked[0], want) || !strings.HasPrefix(asked[1], want) {
			t.Errorf("%v: asked for %v, not only the missing bot's files", names, asked)
		}
	}
	if testsqlite.Locked(t, home) {
		t.Error("the home folder isn't given back")
	}
}
