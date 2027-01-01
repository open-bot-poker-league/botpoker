package main

import (
	"context"
	crand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/compilechild"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/pooldraw"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// drawn is the pool as package pooldraw draws from it: a coach's bots
// grouped by coach name, OBPL Team's by its name (the pool lists no
// accounts; the server's own draw groups by account).
func drawn(pool []client.Entry) []pooldraw.Bot {
	bots := make([]pooldraw.Bot, len(pool))
	for i, e := range pool {
		bots[i] = drawBot(e)
	}
	return bots
}

func drawBot(e client.Entry) pooldraw.Bot {
	return pooldraw.Bot{Fingerprint: e.Fingerprint, Name: e.Name, Version: e.Version, Coach: e.Coach, Owner: e.Coach, Team: e.Coach == limits.TeamCoach}
}

// pickDefenders is pooldraw.Pick over the pool's entries: seat is offered
// each entry drawn, and the answer is the entries passed over.
func pickDefenders(ctx context.Context, pool []client.Entry, leave map[string]bool, n int, seed uint64, table string, seat func(client.Entry) (string, error)) ([]report.Skip, error) {
	byFP := make(map[string]client.Entry, len(pool))
	for _, e := range pool {
		byFP[e.Fingerprint] = e
	}
	_, passed, err := pooldraw.Pick(ctx, drawn(pool), leave, n, seed, table, func(b pooldraw.Bot) (string, error) {
		return seat(byFP[b.Fingerprint])
	})
	var skipped []report.Skip
	for _, s := range passed {
		skipped = append(skipped, report.Skip{Fingerprint: s.Fingerprint, Name: s.Name, Version: s.Version, Coach: s.Coach, Reason: s.Reason})
	}
	return skipped, err
}

// checkBudget is when a table run stops starting checks of pool bots
// (each compiled and started alone) while it draws defenders. It is
// checked before each one: a check under way when it runs out finishes
// first, and if that check seats the fifth defender the table plays. So
// a run can spend this plus one check: its compile, stopped past
// limits.CompileSeconds, and its start, stopped past the arena's start
// timeout, and on top of those reading its files and loading what the
// compile sent back, which no timer stops. It counts the pool bots'
// checks only, not downloads (the network's) nor the coach's own bot.
// Ctrl-C stops a download or a compile under way.
var checkBudget = 2 * time.Minute

// fill draws n bots from pool for a table, at random by seed, as
// pickDefenders does (never one in leave; one per coach). Each bot drawn is downloaded (once:
// botpoker keeps it) and seated alone, the run log naming it; one that
// would not load here, or that this computer has no room for, on the disk or in
// memory to compile it, is skipped, and the draw goes on. Once one is passed over with less than playRoom free, only those
// here already are drawn, to the end and whatever is freed meanwhile:
// hereOnly, and one line says so for the rest, which aren't in skipped. table
// is what the errors call the table ("a league table"), command the command to
// run again; code is the exit code for err.
func fill(ctx context.Context, c *client.Client, base config.Value, st *state.State, log io.Writer, pool []client.Entry,
	leave map[string]bool, n int, seed uint64, table, command string) (seats []play.Seat, skipped []report.Skip, hereOnly bool, code int, err error) {
	stopCode := exitOK
	var checking time.Duration // spent checking pool bots, of checkBudget
	var checked []string       // each bot checked, and how long it took
	short := false             // a bot was skipped for this computer's disk
	lacked := ""               // the memory this computer didn't have to compile a bot, if one was skipped for that
	here := map[string]bool{}  // those skipped for this computer, by fingerprint
	left := map[string]int64{} // the size of those passed over once the disk had no room for any
	var free int64             // on the disk then
	seat := func(e client.Entry) (string, error) {
		if checking >= checkBudget {
			stopCode = exitNetwork // the pool's bots are slow to load: not this computer's fault
			return "", fmt.Errorf("checking the pool's bots took %s, past the %s a run allows, with %d of the %d defenders found. Checked: %s. Nothing was played or uploaded; another run draws other bots",
				checking.Round(time.Millisecond), checkBudget, len(seats), n, strings.Join(checked, "; "))
		}
		dir, err := st.BotDir(e.Fingerprint)
		if err != nil {
			stopCode = exitLocal
			return "", err
		}
		if len(left) > 0 {
			if _, ok := client.Cached(e, dir); !ok {
				left[e.Fingerprint] = e.WasmBytes + e.DataBytes
				return "no disk space", nil
			}
		} else if err := diskShort(st, []client.Entry{e}); err != nil {
			short = true
			if full := (*tooFull)(nil); errors.As(err, &full) && full.free < playRoom {
				fmt.Fprintf(log, "  too little disk space to download a bot (%s is free), so only bots that are here already are drawn\n", size(full.free))
				left[e.Fingerprint], free = e.WasmBytes+e.DataBytes, full.free
				return "no disk space", nil
			}
			here[e.Fingerprint] = true
			why := "too little disk space for it: " + err.Error()
			fmt.Fprintf(log, "  %s: skipped, %s\n", label(e), why)
			return why, nil
		}
		b, err := c.Fetch(ctx, e, dir)
		if client.Gone(err) {
			// Retired between the pool listing and its download: the pool
			// changed under this run, no fault of the server's or the bot's.
			stopCode = exitNetwork
			return "", fmt.Errorf("the pool bot %s (%s) was retired on the server after it listed the pool, so this table can't be seated as drawn. Nothing was played or uploaded; run %s again",
				label(e), fingerprint.Short(e.Fingerprint), command)
		}
		if err != nil {
			stopCode, err = fetchExit(ctx, err, serverError(err, c, base))
			return "", err
		}
		s := play.Seat{Label: e.Name, Version: e.Version, Fingerprint: e.Fingerprint, WasmPath: b.Wasm, DataDir: b.Data}
		began := time.Now()
		err = play.Check(ctx, s)
		if ctx.Err() != nil {
			return "", ctx.Err() // Ctrl-C while it compiled: not the bot's doing
		}
		took := time.Since(began)
		checking += took
		checked = append(checked, fmt.Sprintf("%s (%s) %s", label(e), fingerprint.Short(e.Fingerprint), took.Round(time.Millisecond)))
		if none := (*compilechild.NoRoom)(nil); errors.As(err, &none) {
			lacked, here[e.Fingerprint] = none.Lacked(), true
			why := fmt.Sprintf("this computer doesn't have %s that compiling it may take. The bot isn't blamed", lacked)
			fmt.Fprintf(log, "  %s: skipped: %s\n", label(e), why)
			return why, nil
		}
		var stopped *play.StartError // however it stopped, another can be drawn
		if errors.Is(err, play.ErrLocal) && !errors.As(err, &stopped) {
			stopCode = exitLocal // this computer's trouble, as a file it could not read: not the bot's fault
			return "", unjudged(s, err)
		} else if err != nil {
			why := oneLine(err.Error())
			fmt.Fprintf(log, "  %s: skipped, it would not load here: %s\n", label(e), why)
			return why, nil
		}
		fmt.Fprintf(log, "  %s\n", label(e))
		seats = append(seats, s)
		return "", nil
	}
	skipped, err = pickDefenders(ctx, pool, leave, n, seed, table, seat)
	skipped = slices.DeleteFunc(skipped, func(s report.Skip) bool { _, ok := left[s.Fingerprint]; return ok })
	for i, s := range skipped {
		skipped[i].ThisComputer = here[s.Fingerprint]
	}
	switch {
	case ctx.Err() != nil: // Ctrl-C during the draw, whatever it was doing then
		return nil, nil, false, exitInterrupted, errors.New("stopped by Ctrl-C")
	case err != nil:
		if stopCode == exitOK { // the pool can't fill the table
			stopCode = exitNetwork
			if lacked != "" {
				also := ""
				if short {
					also = " Free some disk space too: there was too little for some of them."
				}
				stopCode, err = exitLocal, fmt.Errorf("%s needs %d defenders, and only %d could be seated: this computer doesn't have %s that compiling others may take. Nothing was played or uploaded.%s Close other programs, then run %s again",
					table, n, len(seats), lacked, also, command)
			} else if len(left) > 0 { // err would name every one of them
				// The least that helps: room for the smallest of them.
				need := playRoom - free
				for i, b := range slices.Sorted(maps.Values(left)) {
					if i < n-len(seats) {
						need += b
					}
				}
				stopCode, err = exitLocal, fmt.Errorf("%s needs %d defenders, and only %d could be seated: the disk that holds %s has too little space to download others. Nothing was played or uploaded. Free at least %s more, then run %s again",
					table, n, len(seats), filepath.Join(st.Dir, "bots"), size(need), command)
			} else if short {
				stopCode, err = exitLocal, fmt.Errorf("%w. The disk has too little space for some of them: free some, then run %s again", err, command)
			}
		}
		return nil, nil, false, stopCode, err
	}
	return seats, skipped, len(left) > 0, exitOK, nil
}

// randomSeed is a table seed that is not 0 (0 asks for a random one).
func randomSeed() uint64 {
	var b [8]byte
	for {
		crand.Read(b[:])
		if s := binary.LittleEndian.Uint64(b[:]); s != 0 {
			return s
		}
	}
}

// unjudged is err, from play.Check of s, with s's name in front if s stopped
// and this computer can't say whose fault that was: the text is about "it".
func unjudged(s play.Seat, err error) error {
	if errors.As(err, new(*session.Undecided)) {
		return fmt.Errorf("%s (%s): %w", s.Name(), fingerprint.Short(s.Fingerprint), err)
	}
	return err
}
