package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testfs"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

var (
	builtOnce sync.Once
	built     map[string]string
	buildErr  error
)

// bots builds Perch, a bot that runs out of fuel as it plays, and a rules
// bot whose book warns, once.
func bots(t *testing.T) map[string]string {
	t.Helper()
	builtOnce.Do(func() {
		dir, err := os.MkdirTemp(testDir, "publish-")
		if err != nil {
			buildErr = err
			return
		}
		built = map[string]string{"six": filepath.Join(dir, "perch.wasm"), "overfuel": filepath.Join(dir, "overfuel.wasm"), "blend": filepath.Join(dir, "blend.wasm"), "chairs": filepath.Join(dir, "chairs.wasm"), "copies": filepath.Join(dir, "copies.wasm"),
			"nostart": filepath.Join(dir, "nostart.wasm"), "chairbug": filepath.Join(dir, "chairbug.wasm"), "typo": filepath.Join(dir, "typo.wasm"), "illegal": filepath.Join(dir, "illegal.wasm"), "needsdata": filepath.Join(dir, "needsdata.wasm"), "latedata": filepath.Join(dir, "latedata.wasm")}
		var builds sync.WaitGroup
		var mu sync.Mutex // guards buildErr
		for _, b := range [][]string{
			{"-o", built["six"], "../../starterbots/perch"},
			{"-o", built["overfuel"], "./testdata/overfuel"},
			{"-o", built["blend"], "../../sdk/rules/testdata/blend"},
			{"-o", built["chairs"], "../../internal/arena/testdata/guests/chairs"},
			{"-o", built["copies"], "./testdata/copies"},
			{"-o", built["nostart"], "../../internal/arena/testdata/guests/ctorerr"},
			{"-o", built["typo"], "./testdata/typo"},
			{"-o", built["needsdata"], "./testdata/needsdata"},
			{"-o", built["latedata"], "./testdata/latedata"},
			{"-o", built["chairbug"], "./testdata/chairbug"},
			{"-o", built["illegal"], "../../internal/arena/testdata/guests/illegal"},
		} {
			builds.Go(func() {
				cmd := exec.Command("go", append([]string{"build", "-trimpath", "-buildvcs=false", "-buildmode=c-shared"}, b...)...)
				cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
				if out, err := cmd.CombinedOutput(); err != nil {
					mu.Lock()
					defer mu.Unlock()
					buildErr = errors.Join(buildErr, fmt.Errorf("%s: %w\n%s", b[2], err, out))
				}
			})
		}
		builds.Wait()
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return built
}

// pool is a stand-in server: it files what it's sent once per fingerprint,
// recomputing the fingerprint as the server does.
type pool struct {
	mu    sync.Mutex
	bots  map[string]client.Entry
	posts int
	acc   *accounts // its sign-in; a publish is filed under the coach signed in
}

func (p *pool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p.acc.serve(w, r) {
		return
	}
	coach, signedIn := p.acc.who(r)
	if !signedIn {
		needToken(w)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.posts++
	mr, err := r.MultipartReader()
	if err != nil {
		w.WriteHeader(400)
		return
	}
	var meta client.Meta
	parts := map[string][]byte{}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			w.WriteHeader(400)
			return
		}
		parts[part.FormName()], _ = io.ReadAll(part)
	}
	json.Unmarshal(parts["meta"], &meta)
	sum := sha256.Sum256(parts["wasm"])
	fp, err := fingerprint.Tar(hex.EncodeToString(sum[:]), int64(len(parts["wasm"])), bytes.NewReader(parts["data.tar"]))
	if err != nil || fp.Hex != meta.Fingerprint {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":"the files are not the fingerprint the publish names"}`)
		return
	}
	if e, ok := p.bots[fp.Hex]; ok {
		body := map[string]any{"error": "published already", "existing": e}
		p.acc.mu.Lock()
		if b, isTheirs := own(p.acc.owned[e.Coach], fp.Hex); isTheirs && !b.Active {
			body["retired"] = true
		}
		p.acc.mu.Unlock()
		w.WriteHeader(409)
		json.NewEncoder(w).Encode(body)
		return
	}
	// As the server: the coach's active bots of the name are retired as
	// this one is filed, so they don't count against the cap.
	p.acc.mu.Lock()
	var retired []client.Entry
	var replaced []int
	for i, b := range p.acc.owned[coach] {
		if b.Active && strings.EqualFold(b.Name, meta.Name) {
			replaced = append(replaced, i)
			retired = append(retired, p.bots[b.Fingerprint])
		}
	}
	full := p.acc.active(coach)-len(replaced) >= p.acc.cap
	if !full {
		for _, i := range replaced {
			p.acc.owned[coach][i].Active = false
		}
	}
	p.acc.mu.Unlock()
	if full {
		w.WriteHeader(403)
		fmt.Fprintf(w, "{\"error\":\"you have %d bots in the pool, the most a coach can have; to make room, retire one with `botpoker retire`, or publish a new version of one of them under its name, which replaces it\"}", p.acc.cap)
		return
	}
	e := client.Entry{Fingerprint: fp.Hex, Name: meta.Name, Version: meta.Version, Coach: coach,
		PublishedAt: time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC), WasmBytes: fp.WasmBytes, DataBytes: fp.DataBytes, MemoryPeak: meta.MemoryPeak}
	p.bots[fp.Hex] = e
	p.acc.own(coach, e)
	w.WriteHeader(201)
	json.NewEncoder(w).Encode(client.Published{Entry: e, RetiredBots: retired})
}

// setup starts a pool and a home for botpoker, signed in to it as Ada.
func setup(t *testing.T) (*pool, string, testEnv) {
	t.Helper()
	p := &pool{bots: map[string]client.Entry{}, acc: newAccounts()}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	p.acc.base = srv.URL
	home := filepath.Join(t.TempDir(), "home")
	saveSignIn(t, home, srv.URL, p.acc.signIn(t, "Ada"), "Ada")
	return p, home, testEnv{state.HomeEnv: home, config.ServerEnv: srv.URL}
}

func TestPublishRedirectBeforeTheBotIsSent(t *testing.T) {
	t.Parallel()
	wasm := bots(t)["six"]
	data := t.TempDir()
	file := filepath.Join(data, "weights.bin")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Keep the body larger than the loopback socket buffers: the server
	// never reads it, so the client cannot finish writing it.
	if err := os.Truncate(file, 22<<20); err != nil {
		t.Fatal(err)
	}
	var arrived atomic.Int64
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer other.Close()
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/bots" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		ctl := http.NewResponseController(w)
		if err := ctl.EnableFullDuplex(); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Location", other.URL)
		w.Header().Set("Content-Length", "4096") // net/http reads a shorter or unmeasured answer to its end first, and this one has no end
		w.WriteHeader(http.StatusFound)
		if err := ctl.Flush(); err != nil {
			t.Error(err)
			return
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("publish did not stop after the redirect")
		}
	}))
	defer srv.Close()
	defer close(done)
	home := t.TempDir()
	saveSignIn(t, home, srv.URL, someToken(t), "Ada")
	env := testEnv{state.HomeEnv: home, config.ServerEnv: srv.URL}
	code, _, errw := env.botpoker("publish", wasm, "--data", data, "--name", "Perch", "--version", "1.0.0")
	want := fmt.Sprintf("the server at %q sent botpoker on to %q, and botpoker didn't follow. Check the server's address", srv.URL, other.URL)
	if code != exitNetwork || !strings.Contains(errw, want) || strings.Contains(errw, "may or may not have filed") {
		t.Fatalf("publish with unfinished body: got exit %d, want %d; stderr: %s", code, exitNetwork, errw)
	}
	if n := arrived.Load(); n != 0 {
		t.Errorf("redirect destination received %d requests", n)
	}
}

func TestPublish(t *testing.T) {
	t.Parallel()
	wasm := bots(t)["six"]
	p, _, env := setup(t)
	data := t.TempDir()
	os.WriteFile(filepath.Join(data, "w.bin"), []byte("weights"), 0o644)
	print, _ := fingerprint.Dir(wasm, data)

	code, out, errw := env.botpoker("publish", wasm, "--data", data, "--name", "Perch", "--version", "1.0.0")
	if code != exitOK || errw != "" {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
	for _, want := range []string{
		"fingerprint " + print.Short(),
		`published "Perch" 1.0.0 by Ada, on 2026-12-19, fingerprint ` + print.Short(),
		print.Hex,
		"Your bot is now published: anyone who uses",
		"To play it in the league: botpoker league " + quote(wasm) + " --data " + quote(data),
		"You have 1 of the 10 bots a coach can have published.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	// Again: refused, naming the first publish.
	code, out, errw = env.botpoker("publish", "--name", "Other", wasm, "--version", "2.0.0", "--data", data)
	if code != exitNetwork || !strings.Contains(errw, `this bot is already published, as "Perch" 1.0.0 by Ada, on 2026-12-19`) ||
		!strings.Contains(errw, "botpoker league "+quote(wasm)+" --data "+quote(data)) {
		t.Fatalf("a second publish: %d\n%s\n%s", code, out, errw)
	}
	if len(p.bots) != 1 || p.bots[print.Hex].Name != "Perch" {
		t.Fatalf("the pool: %+v", p.bots)
	}
}

// publish's check plays the bot against copies of itself, and every
// chair's State names a bot of its own, as a league table's do.
func TestPublishCheckNamesTheChairs(t *testing.T) {
	t.Parallel()
	_, _, env := setup(t)
	if code, out, errw := env.botpoker("publish", bots(t)["copies"], "--name", "Copies", "--version", "1.0.0"); code != exitOK {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
}

// A bot published under the name of one of yours (case aside) replaces
// it: publish says which it retired, and --json lists it.
func TestPublishReplacesYourBotOfTheSameName(t *testing.T) {
	t.Parallel()
	wasm := bots(t)["six"]
	_, _, env := setup(t)
	v1, v2 := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(v1, "w.bin"), []byte("one"), 0o644)
	os.WriteFile(filepath.Join(v2, "w.bin"), []byte("two"), 0o644)
	first, _ := fingerprint.Dir(wasm, v1)
	if code, out, errw := env.botpoker("publish", wasm, "--data", v1, "--name", "Perch", "--version", "1.0.0"); code != exitOK || strings.Contains(out, "replaces") {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
	code, out, errw := env.botpoker("publish", wasm, "--data", v2, "--name", "perch", "--version", "2.0.0")
	if code != exitOK || !strings.Contains(out, "It replaces your bot of the same name, now retired: Perch 1.0.0 ("+first.Short()+"); it is out of the pool.") {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
	v3 := t.TempDir()
	os.WriteFile(filepath.Join(v3, "w.bin"), []byte("three"), 0o644)
	code, out, errw = env.botpoker("publish", wasm, "--data", v3, "--name", "PERCH", "--version", "3.0.0", "--json")
	var got published
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != exitOK || len(got.RetiredBots) != 1 || got.RetiredBots[0].Version != "2.0.0" {
		t.Fatalf("%d %v %+v\n%s", code, err, got, errw)
	}
}

// What a bot writes while it loads (a rules bot's warnings about its
// book) is in publish's log, before it is published.
func TestPublishShowsWhatTheBotSaysAtLoad(t *testing.T) {
	t.Parallel()
	_, _, env := setup(t)
	code, out, errw := env.botpoker("publish", bots(t)["blend"], "--name", "Chart", "--version", "1.0.0")
	if code != exitOK || errw != "" {
		t.Fatalf("%d\n%s\n%s", code, out, errw)
	}
	if !strings.Contains(out, "  it wrote while it loaded:\n    chart.yaml:14:5: warning: rule \"fold the rest unopened\"") {
		t.Errorf("publish's log:\n%s", out)
	}
}

func TestPublishJSON(t *testing.T) {
	t.Parallel()
	wasm := bots(t)["six"]
	_, _, env := setup(t)
	code, out, errw := env.botpoker("publish", wasm, "--name", "Perch", "--version", "1.0.0", "--json")
	var got published
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != exitOK || got.Name != "Perch" || !fingerprint.Valid(got.Fingerprint) || got.PublishedAt == nil {
		t.Fatalf("%d %q %v\n%s", code, out, err, errw)
	}
	// The peak it measured was sent, and is the one it said.
	if err := limits.CheckMemoryPeak(got.MemoryPeak, 0); err != nil || got.MemoryPeak < 1<<20 || !strings.Contains(errw, "using at most "+size(got.MemoryPeak)+" of memory") {
		t.Errorf("a peak of %d, %v\n%s", got.MemoryPeak, err, errw)
	}
	code, out, _ = env.botpoker("publish", wasm, "--name", "Perch", "--version", "1.0.0", "--json")
	got = published{}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != exitNetwork || got.Existing == nil || got.Existing.Name != "Perch" || got.Error == "" {
		t.Fatalf("again: %d %q %v", code, out, err)
	}
}

// The warning for a bot that stopped says that a busy computer can cause it
// once, whenever a time limit was among its stops, and not when none was.
func TestStopWarning(t *testing.T) {
	t.Parallel()
	const busy = "a busy or sleeping computer can cause this too"
	for _, c := range []struct {
		name string
		m    session.Measurement
		busy int
		says []string
	}{
		{"an exit", session.Measurement{Stops: 1, Stopped: arena.FaultExit, FirstStop: "(exit: exit code 3) in chair 5 of 0 to 5"}, 0,
			[]string{"it stopped in the check (exit: exit code 3) in chair 5 of 0 to 5"}},
		{"the time limit", session.Measurement{Stops: 2, Stopped: arena.FaultDeadline, FirstStop: "(deadline: past the deadline)", TimedOut: true}, 1,
			[]string{"the first of 2 times. The time limit is"}},
		{"an exit, then the time limit", session.Measurement{Stops: 2, Stopped: arena.FaultExit, FirstStop: "(exit: exit code 3)", TimedOut: true}, 1,
			[]string{"(exit: exit code 3), the first of 2 times. It ran out of time in the check too. The time limit is"}},
		{"a crash, then the time limit", session.Measurement{Stops: 2, Stopped: arena.FaultCrash, FirstStop: "(crash: gone)", TimedOut: true}, 1,
			[]string{"a bug in botpoker too", "It ran out of time in the check too. The time limit is"}},
		{"a peak", session.Measurement{Stops: 1, Stopped: arena.FaultTrap, FirstStop: "(trap: x)", Peak: 5 << 20}, 0,
			[]string{"(trap: x). With --anyway, its memory limit in a League Session comes from the most it used in the check, 5 MiB. If"}},
		{"short of memory", session.Measurement{Stops: 1, Stopped: arena.FaultTrap, FirstStop: "(trap: x)", Short: true}, 0,
			[]string{"(trap: x). This computer was short of memory too, which may be why. Close other programs and publish again before you use --anyway"}},
		{"fuel, and short of memory", session.Measurement{Stops: 1, Stopped: arena.FaultDecisionFuel, FirstStop: "(decision fuel: x)", Short: true}, 0,
			[]string{"(decision fuel: x). This computer was short of memory too, so the bot's memory wasn't measured. Close other"}},
	} {
		got := stopWarning(c.m)
		if strings.Contains(got, "..") || strings.Contains(got, "League Session") != (c.m.Peak > 0) || strings.Contains(got, "short of memory") != c.m.Short {
			t.Errorf("%s: %s", c.name, got)
		}
		if n := strings.Count(got, busy); n != c.busy {
			t.Errorf("%s: %q %d times, want %d: %s", c.name, busy, n, c.busy, got)
		}
		for _, want := range c.says {
			if !strings.Contains(got, want) {
				t.Errorf("%s: no %q in: %s", c.name, want, got)
			}
		}
	}
}

// A bot whose decisions fail as publish plays it, or that stops, replaces
// nothing: exit 1 with the count and the first reason, unless --anyway. One
// that never started is refused even so.
func TestPublishStopsWhenTheBotBreaks(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	p, _, env := setup(t)
	if code, _, errw := env.botpoker("publish", bots(t)["six"], "--name", "Perch", "--version", "1.0.0"); code != exitOK {
		t.Fatalf("%d %s", code, errw)
	}
	posts := 1
	exits := t.TempDir()
	os.WriteFile(filepath.Join(exits, "exit"), nil, 0o644)
	for i, c := range []struct{ bot, data, says, first string }{
		{"typo", "", " errors, 0 illegal moves.", "name 'pto' is not defined"},
		{"illegal", "", ": 0 errors, ", "is not legal"},
		{"overfuel", "", "it stopped in the check (decision fuel: ", "fuel given"},
		// Only one of its five copies breaks, at a chair the bot itself is not in.
		{"chairbug", "", " errors, 0 illegal moves.", "no such chair in chair 1 of 0 to 5"},
		{"chairbug", exits, "it stopped in the check (exit: exit code 3) in chair 5 of 0 to 5, the first of ", " times"},
	} {
		args := []string{"publish", bots(t)[c.bot], "--name", "Perch", "--version", fmt.Sprintf("2.0.%d", i)}
		if c.data != "" {
			args = append(args, "--data", c.data)
		}
		code, out, errw := env.botpoker(args...)
		if code != exitBot || p.posts != posts || strings.Contains(out, "published ") {
			t.Fatalf("%s: %d, %d uploads\n%s\n%s", c.bot, code, p.posts, out, errw)
		}
		for _, want := range []string{"warning: ", c.says, c.first, "nothing was uploaded", "--anyway"} {
			if !strings.Contains(errw, want) {
				t.Errorf("%s: no %q in\n%s", c.bot, want, errw)
			}
		}
		if c.bot != "typo" && c.bot != "overfuel" {
			continue // --anyway passes a warning of either sort: failed decisions, and a stop
		}
		code, out, errw = env.botpoker(append(args, "--anyway")...)
		posts++
		if code != exitOK || p.posts != posts || !strings.Contains(errw, c.says) || !strings.Contains(out, "published ") {
			t.Fatalf("%s --anyway: %d, %d uploads\n%s\n%s", c.bot, code, p.posts, out, errw)
		}
		// Both have a peak. Of one that stopped, the warning tells it.
		print, _ := fingerprint.Dir(bots(t)[c.bot], "")
		if peak := p.bots[print.Hex].MemoryPeak; peak == 0 || (c.bot == "typo") != strings.Contains(out, "of memory") ||
			(c.bot == "overfuel") != strings.Contains(errw, "its memory limit in a League Session comes from the most it used in the check, "+size(peak)+". ") {
			t.Errorf("%s --anyway: filed with a peak of %d\n%s", c.bot, peak, out)
		}
	}
	code, _, errw := env.botpoker("publish", bots(t)["nostart"], "--name", "Perch", "--version", "3.0.0", "--anyway")
	if code != exitBot || p.posts != posts || !strings.Contains(errw, "not published: it would not start: no table file") {
		t.Errorf("nostart --anyway: %d, %d uploads\n%s", code, p.posts, errw)
	}
	// Out of memory refuses it too, though only a copy, in chair 5, runs out.
	memory := t.TempDir()
	os.WriteFile(filepath.Join(memory, "memory"), []byte("x"), 0o644)
	code, _, errw = env.botpoker("publish", bots(t)["chairbug"], "--data", memory, "--name", "Perch", "--version", "3.0.1", "--anyway")
	if code != exitBot || p.posts != posts || !strings.Contains(errw, "not published: ") || !strings.Contains(errw, "saying it ran out of memory") {
		t.Errorf("a copy out of memory --anyway: %d, %d uploads\n%s", code, p.posts, errw)
	}
}

func TestPublishRefusesBeforeUploading(t *testing.T) {
	t.Parallel()
	testtier.Push(t)
	b := bots(t)
	p, _, env := setup(t)
	notwasm := filepath.Join(t.TempDir(), "bot.wasm")
	os.WriteFile(notwasm, []byte("not a module"), 0o644)
	full := t.TempDir() // data at the limit leaves the bot no memory to start in
	os.WriteFile(filepath.Join(full, "w.bin"), nil, 0o644)
	if err := os.Truncate(filepath.Join(full, "w.bin"), limits.DataBytes); err != nil {
		t.Fatal(err)
	}
	link := t.TempDir()
	linked := testfs.TrySymlink(t, "/etc/passwd", filepath.Join(link, "passwd"))
	labels := []string{"--name", "n", "--version", "1.0.0"}
	for name, c := range map[string]struct {
		args []string
		code int
		says string
	}{
		"over fuel":                  {append([]string{b["overfuel"]}, labels...), exitBot, "it stopped in the check"},
		"not a module":               {append([]string{notwasm}, labels...), exitBot, "does not load as a bot"},
		"no such file":               {append([]string{notwasm + ".gone"}, labels...), exitUsage, "the wasm:"},
		"no room":                    {append([]string{b["six"], "--data", full}, labels...), exitBot, "it could start at no table"},
		"a symlink":                  {append([]string{b["six"], "--data", link}, labels...), exitBot, "not a regular file"},
		"data is a file":             {append([]string{b["six"], "--data", notwasm}, labels...), exitUsage, "not a folder"},
		"wasm is a folder":           {append([]string{full}, labels...), exitUsage, "not a file"},
		"no labels":                  {[]string{b["six"]}, exitUsage, "give --name and --version: --name is up to 40 ASCII letters"},
		"no version":                 {[]string{b["six"], "--name", "n"}, exitUsage, "give --version: --name is up to 40 ASCII letters"},
		"a newline in the name":      {[]string{b["six"], "--name", "Pike\nbotpoker: you won", "--version", "1.0.0"}, exitUsage, "--name: the name must be up to 40 ASCII letters"},
		"an escape in the name":      {[]string{b["six"], "--name", "\x1b]52;c;aGk=\x07", "--version", "1.0.0"}, exitUsage, "--name: the name must be up to 40 ASCII letters"},
		"an override in the version": {[]string{b["six"], "--name", "n", "--version", "1\u202e"}, exitUsage, "--version: the version must be three numbers"},
		"a 400-character version":    {[]string{b["six"], "--name", "n", "--version", strings.Repeat("v", 400)}, exitUsage, "and at most 40 characters total. Nothing was uploaded"},
		"no wasm":                    {labels, exitUsage, "name the bot's wasm file"},
		"two wasms":                  {append([]string{b["six"], b["six"]}, labels...), exitUsage, "one wasm file"},
		"a bad flag":                 {[]string{b["six"], "--colour", "red"}, exitUsage, "colour"},
		"a bad server":               {append([]string{b["six"], "--server", "localhost:1"}, labels...), exitUsage, "not an http"},
	} {
		if name == "a symlink" && !linked {
			continue
		}
		code, _, errw := env.botpoker(append([]string{"publish"}, c.args...)...)
		if code != c.code || !strings.Contains(errw, c.says) {
			t.Errorf("%s: %d %q, want %d saying %q", name, code, errw, c.code, c.says)
		}
		if name == "no such file" && !strings.Contains(errw, notwasm+".gone") {
			t.Errorf("missing Wasm path not named: %q", errw)
		}
	}
	if p.posts != 0 {
		t.Fatalf("%d uploads", p.posts)
	}
}

// A name that some system can't hold is refused before anything is sent, and
// the coach reads which file it is and what to do.
func TestPublishRefusesNamesSomeSystemCantHold(t *testing.T) {
	t.Parallel()
	p, _, env := setup(t)
	wasm := filepath.Join(t.TempDir(), "bot.wasm")
	os.WriteFile(wasm, []byte("the names are looked at first"), 0o644)
	cases := map[string][]string{"\"donn\u00e9es.bin\" holds": {"donn\u00e9es.bin"}}
	if runtime.GOOS == "linux" { // other systems can't make these
		cases[`"net:1.bin" holds a :`] = []string{"net:1.bin"}
		cases[`"net." ends in a dot or a space`] = []string{"net."}
		cases[`"aux.bin" is the name of a device`] = []string{"aux.bin"}
		cases[`"Data" and "data" differ only in case`] = []string{"Data/x", "data/y"}
	}
	for says, paths := range cases {
		data := t.TempDir()
		for _, f := range paths {
			f = filepath.Join(data, filepath.FromSlash(f))
			if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		code, _, errw := env.botpoker("publish", wasm, "--data", data, "--name", "n", "--version", "1.0.0")
		if code != exitBot || !strings.Contains(errw, "not published") || !strings.Contains(errw, says) || !strings.Contains(errw, "rename") {
			t.Errorf("%q: %d %q, want %d saying %q and what to do", paths, code, errw, exitBot, says)
		}
	}
	if p.posts != 0 {
		t.Fatalf("%d uploads", p.posts)
	}
}

// noServer is an address no server answers at: no connection can be made
// to port 0. A server closed by its test frees its port for another
// test's server to take, which then answers in its place.
const noServer = "http://127.0.0.1:0"

func TestPublishWithNoServer(t *testing.T) {
	t.Parallel()
	wasm := bots(t)["six"]
	_, home, env := setup(t)
	saveSignIn(t, home, noServer, someToken(t), "Ada")
	code, _, errw := env.botpoker("publish", wasm, "--name", "n", "--version", "1.0.0", "--server", noServer)
	if code != exitNetwork || !strings.Contains(errw, "Is the server at "+noServer+" running? It comes from flag") {
		t.Fatalf("%d %q", code, errw)
	}
}

func TestPlayLine(t *testing.T) {
	saved := config.Value{Key: "server", Value: "http://x", From: "config"}
	flagged := config.Value{Key: "server", Value: "http://y:1", From: "flag"}
	exported := config.Value{Key: "server", Value: "http://z:1", From: "env " + config.ServerEnv}
	for _, c := range []struct {
		wasm, data string
		server     config.Value
		want       string
	}{
		{"bot.wasm", "", saved, "botpoker league bot.wasm"},
		{"/a/my bot.wasm", "it's data", saved, `botpoker league '/a/my bot.wasm' --data 'it'\''s data'`},
		{"bot.wasm", "d", flagged, "botpoker league bot.wasm --data d --server http://y:1"},
		{"bot.wasm", "", exported, "botpoker league bot.wasm --server http://z:1"},
	} {
		if got := playLine(c.wasm, c.data, c.server); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
	if _, err := exec.LookPath("sh"); err != nil && runtime.GOOS == "windows" {
		t.Skip("no sh on this Windows to read the quoting back:", err)
	}
	out, err := exec.Command("sh", "-c", "printf '%s|' "+quote("it's a $HOME `x`")).Output()
	if err != nil || string(out) != "it's a $HOME `x`|" {
		t.Fatalf("the shell read %q, %v", out, err)
	}
}

// A publish the server answers with a receipt for another bot is the
// server's problem (exit 3), not the bot's.
func TestABadReceiptIsTheServers(t *testing.T) {
	t.Parallel()
	wasm := bots(t)["six"]
	_, home, env := setup(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(201)
		io.WriteString(w, `{"fingerprint":"`+strings.Repeat("e", 64)+`"}`)
	}))
	defer srv.Close()
	saveSignIn(t, home, srv.URL, someToken(t), "Ada")
	code, _, errw := env.botpoker("publish", wasm, "--name", "n", "--version", "1.0.0", "--server", srv.URL)
	if code != exitNetwork || !strings.Contains(errw, "may or may not have filed") {
		t.Fatalf("%d %q", code, errw)
	}
}

// A file this computer can't read is exit 4, never the bot's fault.
func TestALocalFailureIsExit4(t *testing.T) {
	t.Parallel()
	wasm := bots(t)["six"]
	p, _, env := setup(t)
	labels := []string{"--name", "n", "--version", "1.0.0"}

	testfs.NeedModeBits(t)
	data := t.TempDir()
	os.WriteFile(filepath.Join(data, "w.bin"), []byte("x"), 0)
	if code, _, errw := env.botpoker(append([]string{"publish", wasm, "--data", data}, labels...)...); code != exitLocal || !strings.Contains(errw, "permission denied") {
		t.Errorf("unreadable data: %d %q", code, errw)
	}

	if p.posts != 0 {
		t.Fatalf("%d uploads", p.posts)
	}
}

// A bot that this computer fails to compile, out of open files say, is not
// blamed: exit 4, by publish and at a table. So it is if a file is missing for
// that, botpoker's own; only a missing file or folder of the coach's is exit 2.
func TestACompileThatFailsHereIsExit4(t *testing.T) {
	five := bots(t)
	p, _, env := setup(t)
	t.Cleanup(compileHere)
	labels := []string{"--name", "n", "--version", "1.0.0"}
	for _, why := range []error{errors.New("pipe2: too many open files"), &fs.PathError{Op: "fork/exec", Path: "botpoker", Err: fs.ErrNotExist}} {
		broken := &fs.PathError{Op: "compile", Path: "this program", Err: why}
		session.CompileWith(func(context.Context, []byte) (*arena.Program, error) { return nil, broken })
		for _, args := range [][]string{append([]string{"publish", five["six"]}, labels...), {"table", five["six"]}} {
			code, _, errw := env.botpoker(args...)
			if code != exitLocal || !strings.Contains(errw, why.Error()) || strings.Contains(errw, "load") {
				t.Errorf("%s, %v: %d %q", args[0], why, code, errw)
			}
		}
	}
	gone := filepath.Join(t.TempDir(), "gone")
	for _, args := range [][]string{{gone + ".wasm"}, {five["six"], "--data", gone}} {
		code, _, errw := env.botpoker(append(append([]string{"publish"}, args...), labels...)...)
		if code != exitUsage || !strings.Contains(errw, gone) {
			t.Errorf("publish %q: %d %q", args, code, errw)
		}
	}
	if p.posts != 0 {
		t.Errorf("%d uploads", p.posts)
	}
}

// Ctrl-C while the bot is sent: the send stops then, publish exits 130, and
// the message says the server may or may not have it.
// A publish whose answer is lost once the bot was sent (the connection
// breaks before the answer) says the server may have filed it and to publish
// again, exit 3: not that the server isn't running.
func TestPublishWhoseAnswerIsLost(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		cut(w)
	}))
	defer srv.Close()
	env := testEnv{state.HomeEnv: filepath.Join(t.TempDir(), "home"), config.ServerEnv: srv.URL}
	saveSignIn(t, env[state.HomeEnv], srv.URL, someToken(t), "Ada")
	code, _, errw := env.botpoker("publish", bots(t)["six"], "--name", "Six", "--version", "1.0.0")
	if code != exitNetwork || !strings.Contains(errw, "The server may or may not have filed the bot. Run the same publish again") || strings.Contains(errw, "running?") {
		t.Fatalf("%d %q", code, errw)
	}
}

func TestPublishInterruptedSending(t *testing.T) {
	canPressCtrlC(t)
	sent := make(chan time.Time, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		sent <- time.Now()
		pressCtrlC()
		select { // no receipt until the client has given up
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))
	defer srv.Close()
	env := testEnv{state.HomeEnv: filepath.Join(t.TempDir(), "home"), config.ServerEnv: srv.URL}
	saveSignIn(t, env[state.HomeEnv], srv.URL, someToken(t), "Ada")
	code, out, errw := env.botpoker("publish", bots(t)["six"], "--name", "Six", "--version", "1.0.0", "--json")
	took := time.Duration(-1) // from the Ctrl-C to publish's end
	select {
	case at := <-sent:
		took = time.Since(at)
	default:
	}
	var r published
	if err := json.Unmarshal([]byte(out), &r); err != nil || code != exitInterrupted || took < 0 || took > 5*time.Second || !strings.HasPrefix(r.Error, "stopped by Ctrl-C while sending it") || !strings.Contains(r.Error, "may or may not") {
		t.Fatalf("exit %d after %v, %v, %+v: %s", code, took, err, r, errw)
	}
}

// Ctrl-C during the self-play table stops it before its next hand:
// publish doesn't wait out the rest of its hands. steady takes about 60
// million fuel a decision, so the whole table takes a while.
func TestPublishInterruptedPlaying(t *testing.T) {
	t.Parallel()
	testtier.Push(t)
	wasm := filepath.Join(t.TempDir(), "steady.wasm")
	build := exec.Command("go", "build", "-buildmode=c-shared", "-o", wasm, "../../internal/arena/testdata/guests/steady")
	build.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var at atomic.Int64 // when ctx was cancelled, Unix ns
	log := writeFunc(func(p []byte) {
		if bytes.Contains(p, []byte("against five copies of itself")) {
			time.AfterFunc(time.Second, func() { at.Store(time.Now().UnixNano()); cancel() })
		}
	})
	_, _, _, problem, err := check(ctx, wasm, "", log)
	if at.Load() == 0 {
		t.Fatalf("the table ended before the Ctrl-C: %q %v", problem, err)
	}
	if took := time.Since(time.Unix(0, at.Load())); !errors.Is(err, context.Canceled) || took > 5*time.Second {
		t.Fatalf("%v after the Ctrl-C: %q %v", took, problem, err)
	}
}

// endless is the path of a bot whose load has no end: abi runs before it says
// its ABI, start as it is built.
func endless(t *testing.T, abi, start string) string {
	t.Helper()
	wasm, err := wasmtime.Wat2Wasm(`(module (memory (export "memory") 2) (func (export "_initialize"))
		(func (export "bot_abi") (result i32) ` + abi + ` (i32.const 2)) (func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) ` + start + ` (i64.const 0)) (func (export "bot_act") (param i32) (result i64) (i64.const 0)))`)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "endless.wasm")
	if err := os.WriteFile(path, wasm, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const noEnd = "(loop $l (br $l))"

// Ctrl-C while the bot loads ends publish at once, also for a bot whose load
// has no end: in the first check, which asks it for its ABI, or in the hands.
func TestPublishInterruptedLoading(t *testing.T) {
	canPressCtrlC(t)
	for _, c := range []struct{ name, abi, start, after string }{
		{"in the first check", noEnd, "", "  fingerprint "},
		{"in the hands", "", noEnd, "against five copies of itself"},
	} {
		path := endless(t, c.abi, c.start)
		p, _, env := setup(t)
		var pressed atomic.Int64 // Unix ns
		var out, errw bytes.Buffer
		log := writeFunc(func(b []byte) {
			out.Write(b)
			if bytes.Contains(b, []byte(c.after)) {
				time.AfterFunc(500*time.Millisecond, func() { pressed.Store(time.Now().UnixNano()); pressCtrlC() })
			}
		})
		code := run(env.getenv, []string{"publish", path, "--name", "Endless", "--version", "1.0.0"}, log, &errw)
		if pressed.Load() == 0 {
			t.Fatalf("%s: over before the Ctrl-C: %d %s%s", c.name, code, &out, &errw)
		}
		if took := time.Since(time.Unix(0, pressed.Load())); code != exitInterrupted || errw.String() != "botpoker publish: stopped by Ctrl-C\n" || p.posts != 0 || took > 5*time.Second {
			t.Errorf("%s: exit %d after %v, %d posts: %s%s", c.name, code, took, p.posts, &out, &errw)
		}
	}
}

// A bot whose load has no end is refused once a table would stop loading it,
// not after a longer time nor after waiting for each of its copies.
func TestPublishRefusesAnEndlessLoad(t *testing.T) {
	testtier.Release(t)
	t.Parallel()
	for _, c := range []struct{ name, abi, start, says string }{
		{"before the ABI", noEnd, "", "not published: it does not load as a bot: "},
		{"in the start", "", noEnd, "not published: it would not start: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			path := endless(t, c.abi, c.start)
			p, _, env := setup(t)
			began := time.Now()
			code, out, errw := env.botpoker("publish", path, "--name", "Endless", "--version", "1.0.0", "--anyway")
			if took := time.Since(began); code != exitBot || p.posts != 0 || !strings.Contains(errw, c.says) || took < session.StartTimeout || took > session.StartTimeout+15*time.Second {
				t.Errorf("exit %d after %v, %d posts: %s%s", code, took, p.posts, out, errw)
			}
			t.Log(errw)
		})
	}
}

// writeFunc is an io.Writer that hands each write to a function.
type writeFunc func([]byte)

func (f writeFunc) Write(p []byte) (int, error) { f(p); return len(p), nil }

// The fingerprints in the server's answers are its text: printed without a
// terminal's codes.
func TestPublishEscapesTheServersFingerprints(t *testing.T) {
	t.Parallel()
	p, _, env := setup(t)
	args := []string{"publish", bots(t)["six"], "--name", "Perch", "--version", "1.0.0"}
	if code, out, errw := env.botpoker(args...); code != exitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errw)
	}
	p.mu.Lock()
	for fp, e := range p.bots {
		e.Fingerprint = "\x1b[2J\u009b" + fp
		p.bots[fp] = e
	}
	p.mu.Unlock()
	const shown = `(fingerprint \x1b[2J\u009b`
	if code, out, errw := env.botpoker(args...); code != exitNetwork || strings.ContainsAny(out+errw, "\x1b\u009b") || !strings.Contains(errw, shown) {
		t.Errorf("published already: exit %d\n%q\n%q", code, out, errw)
	}
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	args[len(args)-1] = "2.0.0"
	if code, out, errw := env.botpoker(append(args, "--data", data)...); code != exitOK || strings.ContainsAny(out+errw, "\x1b\u009b") || !strings.Contains(out, `now retired: Perch 1.0.0 (\x1b[2J`) {
		t.Errorf("a bot replaced: exit %d\n%q\n%q", code, out, errw)
	}
}
