package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/room"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// freeDisk is what the disk of a botpoker folder has free in a test, by the
// folder: the tests run side by side.
var freeDisk sync.Map

func testDisk(dir string) (room.Disk, error) {
	for home := dir; home != filepath.Dir(home); home = filepath.Dir(home) {
		if free, ok := freeDisk.Load(home); ok {
			return room.Disk{Free: uint64(free.(int))}, nil
		}
	}
	return room.ReadDisk(dir)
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
	if code != exitOK || !strings.Contains(out, "skipped, too little disk space for it: ") {
		t.Errorf("exit %d: %s%s", code, out, errw)
	}
	if err := os.RemoveAll(filepath.Join(home, "bots")); err != nil {
		t.Fatal(err)
	}
	freeDisk.Store(home, 1<<20)
	if code, out, errw = env.botpoker(args...); code != exitLocal || !strings.Contains(errw, "The disk has too little space for some of them: free some, then run table again") || kept(home) != 0 {
		t.Errorf("no room at all: exit %d: %s%s", code, out, errw)
	}
}
