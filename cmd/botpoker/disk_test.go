package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/room"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// freeDisk is what the disk of a botpoker folder has free in a test, by the
// folder, an int or a func() int: the tests run side by side.
var freeDisk sync.Map

// diskLooks is how often each of those disks was looked at, an *atomic.Int64
// by the same folder.
var diskLooks sync.Map

func testDisk(dir string) (room.Disk, error) {
	for home := dir; home != filepath.Dir(home); home = filepath.Dir(home) {
		if free, ok := freeDisk.Load(home); ok {
			looksAt(home).Add(1)
			if now, ok := free.(func() int); ok {
				free = now()
			}
			return room.Disk{Free: uint64(free.(int))}, nil
		}
	}
	return room.ReadDisk(dir)
}

func looksAt(home string) *atomic.Int64 {
	n, _ := diskLooks.LoadOrStore(home, new(atomic.Int64))
	return n.(*atomic.Int64)
}

// kept is how many bots are in home's bots folder.
func kept(home string) int {
	bots, _ := os.ReadDir(filepath.Join(home, "bots"))
	return len(bots)
}

// A session whose opponents don't fit on the disk stays open with nothing
// downloaded or counted against it, is played once there is room, and then
// needs none for them.
func TestLeagueLooksForDiskSpaceFirst(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.server(func(s *leagueServer) {
		for fp, b := range s.bots {
			if fp != x.mine.entry.Fingerprint {
				b.entry.DataBytes += 100 << 20
				s.bots[fp] = b
			}
		}
	})
	freeDisk.Store(x.home, 540<<20) // more than a start asks for, less than 500 MiB and playRoom
	short := []string{"too little disk space for your opponents' files: ", " is needed on the disk that holds " + filepath.Join(x.home, "bots"), "540 MiB is free",
		"Nothing was downloaded or played. Your session stays open until ", "go on with " + x.typed("resume"), "3 left to play"}
	x.want(exitLocal, "league", short...)
	x.want(exitLocal, "resume", short...)
	x.want(exitLocal, "resume", short...)
	x.want(exitLocal, "resume", short...)
	if n := kept(x.home); n != 1 || len(x.s.uploads) != 0 {
		t.Errorf("%d bots kept, not the coach's alone; %d uploads", n, len(x.s.uploads))
	}
	freeDisk.Store(x.home, 600<<20)
	x.want(exitOK, "resume", "all 3 tables count")
	if n := kept(x.home); n != 6 {
		t.Errorf("%d bots kept, not 6", n)
	}

	st, err := state.Open(x.home)
	if err != nil {
		t.Fatal(err)
	}
	var six []client.Entry
	for _, b := range x.s.lastIssued.Bots {
		six = append(six, entryOf(b))
	}
	freeDisk.Store(x.home, 1<<20)
	if err := diskShort(st, six); err != nil {
		t.Errorf("all six are here: %v", err)
	}
	if err := os.Remove(filepath.Join(x.home, "bots", six[5].Fingerprint, "bot.wasm")); err != nil {
		t.Fatal(err)
	}
	if err := diskShort(st, six); err == nil || !strings.HasPrefix(err.Error(), size(six[5].WasmBytes+six[5].DataBytes+playRoom)+" is needed") {
		t.Errorf("one is missing: %v", err)
	}
}

func TestStarterLooksForDiskSpaceFirst(t *testing.T) {
	t.Parallel()
	p, home, env := starterOf(t, must(smallBot()), 5)
	freeDisk.Store(home, playRoom)
	code, _, errw := env.botpoker("starter", bots(t)["six"], "--hands", "10")
	if code != exitLocal || !strings.Contains(errw, "too little disk space for the Starter Bots: ") || p.downloads != 0 {
		t.Errorf("exit %d, %d downloads: %s", code, p.downloads, errw)
	}
}

// A table passes over a bot that doesn't fit, and says it was the disk.
func TestTableSkipsABotTheDiskHasNoRoomFor(t *testing.T) {
	t.Parallel()
	s, mine, home, env := leagueOf(t, must(smallBot()))
	var big leagueBot
	for fp, b := range s.bots {
		if fp != mine.entry.Fingerprint {
			big = b
			break
		}
	}
	big.entry.DataBytes += 100 << 20
	s.bots[big.entry.Fingerprint] = big
	args := []string{"table", mine.wasm, "--data", mine.data, "--hands", "10", "--seed", fmt.Sprint(s.offering(mine, big))}
	freeDisk.Store(home, 100<<20)
	code, out, errw := env.botpoker(args...)
	if code != exitOK || !strings.Contains(out, "skipped, too little disk space for it: ") || !strings.Contains(out, "): too little disk space for it: ") || strings.Contains(out, "not load") {
		t.Errorf("exit %d: %s%s", code, out, errw)
	}

	// No room for any bot, but all that are offered are here: nobody is passed
	// over, so the draw is as on an empty disk, and nothing is said of it.
	freeDisk.Store(home, 49<<20)
	away := func(fp string) bool {
		_, err := os.Stat(filepath.Join(home, "bots", fp, "bot.wasm"))
		return err != nil
	}
	seed := uint64(1)
	for ; slices.ContainsFunc(s.offers(mine, seed), away); seed++ {
		if seed == 10_000 {
			t.Fatal("no table is offered only bots that are here")
		}
	}
	args[len(args)-1] = fmt.Sprint(seed)
	var r report.Results
	code, out, errw = env.botpoker(append(args, "--json")...)
	if err := json.Unmarshal([]byte(out), &r); code != exitOK || err != nil || strings.Contains(errw, "disk") || len(r.Skipped) != 0 || r.HereOnly {
		t.Errorf("all offered are here: exit %d, %v, skipped %v, only those here %v: %s", code, err, r.Skipped, r.HereOnly, errw)
	}

	// With no room for any bot, those that are here still make a table. The
	// others get one line together.
	s.mu.Lock()
	for i := range 30 {
		e := client.Entry{Fingerprint: fmt.Sprintf("%064x", i+1), Name: fmt.Sprint("away", i), Version: "1.0.0", Coach: fmt.Sprint("coach", i), WasmBytes: 9}
		s.bots[e.Fingerprint] = leagueBot{entry: e}
	}
	s.mu.Unlock()
	freeDisk.Store(home, 49<<20)
	const once = "too little disk space to download a bot (49 MiB is free), so only bots that are here already are drawn\n"
	args[len(args)-1] = fmt.Sprint(s.offering(mine, s.bots[fmt.Sprintf("%064x", 1)]))
	code, out, errw = env.botpoker(append(args, "--json")...)
	r = report.Results{}
	if err := json.Unmarshal([]byte(out), &r); code != exitOK || err != nil || strings.Count(errw, once) != 1 || strings.Contains(errw, "away") || len(r.Skipped) != 0 || !r.HereOnly {
		t.Errorf("the bots here: exit %d, %v, skipped %v, only those here %v: %s", code, err, r.Skipped, r.HereOnly, errw)
	}
	const drawn = "so only bots already on this computer were drawn after that."
	if code, out, errw = env.botpoker(args...); code != exitOK || !strings.Contains(out, drawn) {
		t.Errorf("the table doesn't say it: exit %d: %s%s", code, out, errw)
	}
	code, out, errw = env.botpoker("report", filepath.Dir(r.ResultsPath))
	for _, name := range []string{"summary.md", "report.html"} {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(r.ResultsPath), name))
		if err != nil || !strings.Contains(string(b), drawn) {
			t.Errorf("%s doesn't say it: %v", name, err)
		}
	}
	if code != exitOK || !strings.Contains(out, drawn) {
		t.Errorf("the report doesn't say it: exit %d: %s%s", code, out, errw)
	}

	// Room again once a bot was passed over: still none is downloaded, or the
	// table would say what isn't so.
	for seed = 1; !away(s.offers(mine, seed)[0]); seed++ {
	}
	low := true
	freeDisk.Store(home, func() int {
		if low {
			low = false
			return 49 << 20
		}
		return 1 << 30
	})
	before := kept(home)
	again := report.Results{}
	code, out, errw = env.botpoker(append(slices.Clone(args[:len(args)-1]), fmt.Sprint(seed), "--json")...)
	if err := json.Unmarshal([]byte(out), &again); code != exitOK || err != nil || strings.Count(errw, once) != 1 || len(again.Skipped) != 0 || !again.HereOnly || kept(home) != before {
		t.Errorf("room again: exit %d, %v, skipped %v, only those here %v, %d bots kept, not %d: %s", code, err, again.Skipped, again.HereOnly, kept(home), before, errw)
	}
	freeDisk.Store(home, 49<<20)

	// Six bots given: nothing is drawn, so neither the disk nor the server is
	// asked, and nothing is said of them.
	looks := looksAt(home).Load()
	if looks == 0 {
		t.Error("the tables above never looked at the disk")
	}
	six := []string{"table", "--server", "http://127.0.0.1:1", mine.wasm, "--data", mine.data}
	for _, m := range glob(t, filepath.Join(home, "bots", "*", "bot.wasm")) {
		six = append(six, m, "--data", filepath.Join(filepath.Dir(m), "data"))
	}
	r = report.Results{}
	code, out, errw = env.botpoker(append(six, "--hands", "10", "--json")...)
	if err := json.Unmarshal([]byte(out), &r); code != exitOK || err != nil || strings.Contains(errw, "disk") || r.HereOnly {
		t.Errorf("six given: exit %d, %v, only those here %v: %s%s", code, err, r.HereOnly, out, errw)
	}
	if now := looksAt(home).Load(); now != looks {
		t.Errorf("six given: the disk was looked at %d times", now-looks)
	}
	if err := os.RemoveAll(filepath.Join(home, "bots")); err != nil {
		t.Fatal(err)
	}
	if code, out, errw = env.botpoker(args...); code != exitLocal || strings.Count(out, once) != 1 || strings.Contains(out+errw, "away") || kept(home) != 0 ||
		!strings.Contains(errw, "this table needs 5 defenders, and only 0 could be seated: the disk that holds "+filepath.Join(home, "bots")+" has too little space to download others. Nothing was played or uploaded. Free at least 1.0 MiB more, then run table again") {
		t.Errorf("none here: exit %d: %s%s", code, out, errw)
	}

	// Room for some, but not for enough.
	freeDisk.Store(home, 51<<20)
	s.mu.Lock()
	for fp, b := range s.bots {
		b.entry.DataBytes += 100 << 20
		s.bots[fp] = b
	}
	s.mu.Unlock()
	if code, out, errw = env.botpoker(args...); code != exitLocal || !strings.Contains(errw, "The disk has too little space for some of them: free some, then run table again") {
		t.Errorf("none fits: exit %d: %s%s", code, out, errw)
	}
}

// A session that has begun looks for the space again: the coach may have
// emptied the bots folder.
func TestResumeLooksForDiskSpaceAgain(t *testing.T) {
	t.Parallel()
	x := newSessionTest(t)
	x.server(func(s *leagueServer) {
		for fp, b := range s.bots {
			if fp != x.mine.entry.Fingerprint {
				b.entry.DataBytes += 100 << 20
				s.bots[fp] = b
			}
		}
	})
	x.killAtATable()
	bots := filepath.Join(x.home, "bots")
	for _, b := range x.s.lastIssued.Bots[1:] {
		if err := os.RemoveAll(filepath.Join(bots, b.Fingerprint)); err != nil {
			t.Fatal(err)
		}
	}
	freeDisk.Store(x.home, 540<<20)
	x.want(exitLocal, "resume", "too little disk space for your opponents' files: ", "Your session stays open until ")
	if n := kept(x.home); n != 1 {
		t.Errorf("%d bots kept, not the coach's alone", n)
	}
	freeDisk.Store(x.home, 600<<20)
	x.want(exitOK, "resume", "all 3 tables count")
	x.eachOnce()
}
