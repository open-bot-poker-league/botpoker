package client

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
)

// published is a bot as the server holds it: its files and its pool entry.
type published struct {
	entry Entry
	wasm  []byte
	tar   []byte
}

// publish makes a bot from a wasm's bytes and data files (path -> content),
// with its fingerprint computed by package fingerprint from real files.
func publish(t *testing.T, wasm string, data map[string]string) published {
	t.Helper()
	dir := t.TempDir()
	wasmPath := filepath.Join(dir, "bot.wasm")
	if err := os.WriteFile(wasmPath, []byte(wasm), 0o644); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, "data")
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, content := range data {
		p := filepath.Join(dataDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg})
		tw.Write([]byte(content))
	}
	tw.Close()
	if len(data) == 0 {
		dataDir = ""
	}
	p, err := fingerprint.Dir(wasmPath, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	return published{
		entry: Entry{Fingerprint: p.Hex, Name: "b", Version: "1", Coach: "c", WasmBytes: p.WasmBytes, DataBytes: p.DataBytes},
		wasm:  []byte(wasm),
		tar:   buf.Bytes(),
	}
}

// server serves bots' files and pool, and counts the requests it answers.
type server struct {
	*httptest.Server
	requests atomic.Int64
}

func serve(t *testing.T, bots ...published) *server {
	s := &server{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/pool", func(w http.ResponseWriter, r *http.Request) {
		var pool []Entry
		for _, b := range bots {
			pool = append(pool, b.entry)
		}
		json.NewEncoder(w).Encode(pool)
	})
	find := func(fp string) (published, bool) {
		for _, b := range bots {
			if b.entry.Fingerprint == fp {
				return b, true
			}
		}
		return published{}, false
	}
	mux.HandleFunc("GET /v1/bots/{fp}/wasm", func(w http.ResponseWriter, r *http.Request) {
		if b, ok := find(r.PathValue("fp")); ok {
			w.Write(b.wasm)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"no such bot"}`))
	})
	mux.HandleFunc("GET /v1/bots/{fp}/data.tar", func(w http.ResponseWriter, r *http.Request) {
		if b, ok := find(r.PathValue("fp")); ok {
			w.Write(b.tar)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func newClient(t *testing.T, s *server) *Client {
	t.Helper()
	c, err := New(s.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewRefusesAnAddressThatIsNotHTTP(t *testing.T) {
	for _, base := range []string{"", "localhost:8790", "ftp://x", "http://"} {
		if _, err := New(base); err == nil {
			t.Errorf("New(%q) took it", base)
		}
	}
}

// Every spelling of an address is one server.
func TestNewSpellsAnAddressOneWay(t *testing.T) {
	for want, all := range map[string][]string{
		"https://league.example":     {"https://league.example", "https://league.example/", "https://league.example//", "HTTPS://League.Example", "https://league.example:443", "https://league.example:/"},
		"http://localhost":           {"http://localhost:80/", "http://LOCALHOST"},
		"http://localhost:8790":      {"http://Localhost:8790/"},
		"https://league.example:80":  {"https://league.example:80"},
		"https://league.example/Dev": {"https://League.example:443/Dev/"},
		"http://[::1]:8790":          {"http://[::1]:8790/"},
		"http://[::1]":               {"http://[::1]:80", "http://[::1]/"},
	} {
		for _, base := range all {
			if c, err := New(base); err != nil || c.Base() != want {
				t.Errorf("New(%q) is %q, not %q: %v", base, c.Base(), want, err)
			}
		}
	}
}

func TestPoolListsThePublishedBots(t *testing.T) {
	a := publish(t, "wasm a", nil)
	b := publish(t, "wasm b", map[string]string{"x.bin": "x"})
	pool, err := newClient(t, serve(t, a, b)).Pool(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(pool) != 2 || pool[0] != a.entry || pool[1] != b.entry {
		t.Fatalf("pool = %+v", pool)
	}
}

func TestPoolRefusesAnEntryWithoutAWholeFingerprint(t *testing.T) {
	a := publish(t, "wasm a", nil)
	a.entry.Fingerprint = fingerprint.Short(a.entry.Fingerprint)
	if _, err := newClient(t, serve(t, a)).Pool(context.Background()); err == nil {
		t.Fatal("took a short fingerprint")
	}
}

func TestFetchDownloadsAndThenUsesItsCopy(t *testing.T) {
	b := publish(t, "wasm b", map[string]string{"weights.bin": "w", "book/rules.yaml": "r"})
	s := serve(t, b)
	c, cache := newClient(t, s), t.TempDir()
	dir := filepath.Join(cache, b.entry.Fingerprint)
	bot, err := c.Fetch(context.Background(), b.entry, dir)
	if err != nil {
		t.Fatal(err)
	}
	if bot.Wasm != filepath.Join(dir, "bot.wasm") || bot.Data != filepath.Join(dir, "data") {
		t.Fatalf("bot = %+v", bot)
	}
	if got, _ := os.ReadFile(filepath.Join(bot.Data, "book", "rules.yaml")); string(got) != "r" {
		t.Fatalf("book/rules.yaml = %q", got)
	}
	n := s.requests.Load()
	again, err := c.Fetch(context.Background(), b.entry, dir)
	if err != nil || again != bot {
		t.Fatalf("second fetch = %+v, %v", again, err)
	}
	if s.requests.Load() != n {
		t.Fatal("the second fetch asked the server again")
	}
	if left, err := os.ReadDir(cache); err != nil || len(left) != 1 || left[0].Name() != b.entry.Fingerprint {
		t.Fatalf("cache entries after fetch: %v, %v", left, err)
	}
}

func TestFetchOfABotWithoutDataHasNoDataFolder(t *testing.T) {
	b := publish(t, "wasm only", nil)
	bot, err := newClient(t, serve(t, b)).Fetch(context.Background(), b.entry, filepath.Join(t.TempDir(), "b"))
	if err != nil {
		t.Fatal(err)
	}
	if bot.Data != "" {
		t.Fatalf("data = %q", bot.Data)
	}
}

func TestFetchReplacesACopyThatNoLongerChecks(t *testing.T) {
	b := publish(t, "wasm b", map[string]string{"w.bin": "w"})
	c, dir := newClient(t, serve(t, b)), filepath.Join(t.TempDir(), "b")
	bot, err := c.Fetch(context.Background(), b.entry, dir)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(bot.Data, "w.bin"), []byte("changed"), 0o644)
	if _, err := c.Fetch(context.Background(), b.entry, dir); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(bot.Data, "w.bin")); string(got) != "w" {
		t.Fatalf("w.bin = %q", got)
	}
}

// fetchFails fetches what the pool lists as want while the server holds
// served, and expects a refusal that leaves the cache empty.
func fetchFails(t *testing.T, want Entry, served published, says string) {
	t.Helper()
	cache := t.TempDir()
	_, err := newClient(t, serve(t, served)).Fetch(context.Background(), want, filepath.Join(cache, "b"))
	if err == nil || !strings.Contains(err.Error(), says) {
		t.Fatalf("err = %v, want it to say %q", err, says)
	}
	if left, _ := os.ReadDir(cache); len(left) != 0 {
		t.Fatalf("the cache holds %v", left)
	}
}

func TestFetchRefusesFilesWithAnotherFingerprint(t *testing.T) {
	b := publish(t, "wasm b", map[string]string{"w.bin": "w"})
	other := publish(t, "wasm b", map[string]string{"w.bin": "W"})
	other.entry = b.entry
	fetchFails(t, b.entry, other, "fingerprint")
}

func TestFetchRefusesAWasmLargerThanListed(t *testing.T) {
	b := publish(t, "wasm b", nil)
	served := b
	served.wasm = []byte("wasm b, and more")
	fetchFails(t, b.entry, served, "more than the")
}

// A tar of more files than a bot may have is refused as they come, not once
// they are all on the disk.
func TestFetchStopsAtTheMostDataFiles(t *testing.T) {
	b := publish(t, "wasm b", map[string]string{"x": "x"})
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for i := range limits.DataFiles + 50 {
		tw.WriteHeader(&tar.Header{Name: fmt.Sprintf("d%d/f", i), Typeflag: tar.TypeReg, Mode: 0o644})
	}
	tw.Close()
	dir := filepath.Join(t.TempDir(), "data")
	if err := untar(bytes.NewReader(buf.Bytes()), dir, 1); err == nil || !strings.Contains(err.Error(), "more than 1000 files") {
		t.Errorf("unpacked: %v", err)
	}
	if made, err := os.ReadDir(dir); err != nil || len(made) != limits.DataFiles {
		t.Errorf("%d folders made, %v", len(made), err)
	}
	b.tar = buf.Bytes()
	fetchFails(t, b.entry, b, "more than 1000 files")
}

// Folders in a tar are passed over, however many: the bot plays, and no empty
// folder is made.
func TestFetchPassesOverFolders(t *testing.T) {
	b := publish(t, "wasm b", map[string]string{"a/x": "x"})
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, name := range []string{"./", "a/", "../up/"} {
		tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeDir, Mode: 0o755})
	}
	for i := range limits.DataFiles + 50 {
		tw.WriteHeader(&tar.Header{Name: fmt.Sprintf("empty%d/", i), Typeflag: tar.TypeDir, Mode: 0o755})
	}
	tw.WriteHeader(&tar.Header{Name: "./a/x", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1})
	tw.Write([]byte("x"))
	tw.Close()
	b.tar = buf.Bytes()
	bot, err := newClient(t, serve(t, b)).Fetch(context.Background(), b.entry, filepath.Join(t.TempDir(), b.entry.Fingerprint))
	if err != nil {
		t.Fatal(err)
	}
	if made, err := os.ReadDir(bot.Data); err != nil || len(made) != 1 {
		t.Errorf("the data folder holds %v, %v", made, err)
	}
}

func TestFetchRefusesATarEntryOutsideTheDataFolder(t *testing.T) {
	for name, hd := range map[string]tar.Header{
		"dot-dot":  {Name: "../escape", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644},
		"symlink":  {Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		"absolute": {Name: "/abs", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644},
	} {
		t.Run(name, func(t *testing.T) {
			b := publish(t, "wasm b", map[string]string{"x": "x"})
			var buf bytes.Buffer
			tw := tar.NewWriter(&buf)
			tw.WriteHeader(&hd)
			if hd.Size > 0 {
				tw.Write([]byte("x"))
			}
			tw.Close()
			served := b
			served.tar = buf.Bytes()
			fetchFails(t, b.entry, served, "")
		})
	}
}

func TestFetchRefusesWhatThePoolListsAsTooLarge(t *testing.T) {
	b := publish(t, "wasm b", nil)
	big := b.entry
	big.DataBytes = limits.DataBytes + 1
	fetchFails(t, big, b, "data bytes")
}

func TestARefusalCarriesTheServersMessage(t *testing.T) {
	b := publish(t, "wasm b", nil)
	missing := publish(t, "not published", nil)
	_, err := newClient(t, serve(t, b)).Fetch(context.Background(), missing.entry, filepath.Join(t.TempDir(), "m"))
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusNotFound || e.Message != "no such bot" {
		t.Fatalf("err = %v", err)
	}
}

func TestAnUnreachableServerIsSaidSo(t *testing.T) {
	c, err := New(noServer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Pool(context.Background()); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
}

// cutShort serves bot b, but closes the data.tar reply cut bytes short of
// the length it announced.
func cutShort(t *testing.T, b published, cut int) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/wasm"):
			w.Write(b.wasm)
		case strings.HasSuffix(r.URL.Path, "/data.tar"):
			w.Header().Set("Content-Length", strconv.Itoa(len(b.tar)))
			w.Write(b.tar[:len(b.tar)-cut])
		}
	}))
	t.Cleanup(s.Close)
	c, err := New(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestFetchRefusesADataReplyCutShort(t *testing.T) {
	b := publish(t, "wasm b", map[string]string{"w.bin": "w"})
	// Pad the tar to a whole 10 KiB record, as tar(1) writes one: the
	// reader stops at the end marker, well before the reply ends.
	b.tar = append(b.tar, make([]byte, 10240-len(b.tar)%10240)...)
	// 20 bytes short is inside the tar's padding, after its end marker:
	// every file arrived, but the reply did not. 600 short is inside a file.
	for _, cut := range []int{20, len(b.tar) - 600} {
		cache := t.TempDir()
		_, err := cutShort(t, b, cut).Fetch(context.Background(), b.entry, filepath.Join(cache, "b"))
		if err == nil {
			t.Fatalf("cut %d: took it", cut)
		}
		if left, _ := os.ReadDir(cache); len(left) != 0 {
			t.Fatalf("cut %d: the cache holds %v", cut, left)
		}
	}
	if _, err := cutShort(t, b, 0).Fetch(context.Background(), b.entry, filepath.Join(t.TempDir(), "b")); err != nil {
		t.Fatalf("the whole reply: %v", err)
	}
}

// A reply exactly as long as the read budget ends the limit reader by
// itself: only the read after it tells a clean end from a cut connection.
// One byte past the budget is refused: the server files nothing longer.
func TestFetchRefusesADataReplyCutShortAtTheBudget(t *testing.T) {
	b := publish(t, "wasm b", map[string]string{"w.bin": "w"})
	budget := int(b.entry.DataBytes + limits.TarSlack)
	b.tar = append(b.tar, make([]byte, budget-len(b.tar))...)
	for _, kind := range []string{"cut", "whole", "over"} {
		cut := kind == "cut"
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/wasm"):
				w.Write(b.wasm)
			case strings.HasSuffix(r.URL.Path, "/data.tar"):
				n := len(b.tar)
				if cut {
					n++ // promise one byte more than is sent
				}
				if kind == "over" {
					n++
				}
				w.Header().Set("Content-Length", strconv.Itoa(n))
				w.Write(b.tar)
				if kind == "over" {
					w.Write([]byte{0})
				}
			}
		}))
		c, err := New(s.URL)
		if err != nil {
			t.Fatal(err)
		}
		cache := t.TempDir()
		_, err = c.Fetch(context.Background(), b.entry, filepath.Join(cache, "b"))
		s.Close()
		switch kind {
		case "over":
			if err == nil || !strings.Contains(err.Error(), "after the data") {
				t.Fatalf("a reply a byte over the budget: %v", err)
			}
		case "cut":
			if err == nil {
				t.Fatal("a reply cut short at the budget was taken")
			}
			if left, _ := os.ReadDir(cache); len(left) != 0 {
				t.Fatalf("the cache holds %v", left)
			}
		default:
			if err != nil {
				t.Fatalf("a whole reply at the budget: %v", err)
			}
		}
	}
}

func TestPoolCarriesTheBeginnerMark(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `[{"fingerprint":%q,"name":"perch","beginner":true},{"fingerprint":%q,"name":"mine"}]`,
			strings.Repeat("a", 64), strings.Repeat("b", 64))
	}))
	defer s.Close()
	c, err := New(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := c.Pool(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(pool) != 2 || !pool[0].Beginner || pool[1].Beginner {
		t.Fatalf("pool %+v", pool)
	}
}

// Gone is a 410 only: not a 404, a 500 or a server not reached.
func TestGone(t *testing.T) {
	for status, want := range map[int]bool{http.StatusGone: true, http.StatusNotFound: false, http.StatusInternalServerError: false} {
		if got := Gone(fmt.Errorf("wrapped: %w", &Error{Op: "GET /v1/bots/x/wasm", Status: status})); got != want {
			t.Errorf("%d: %v", status, got)
		}
	}
	if Gone(fmt.Errorf("x: %w", ErrUnreachable)) || Gone(nil) {
		t.Error("an unreachable server, or no error, is not gone")
	}
}
