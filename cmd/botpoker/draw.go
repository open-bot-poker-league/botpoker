package main

import (
	"context"
	crand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/client"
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
// would not load here, or that the disk has no room for, is skipped, and the draw goes on. table is what
// the errors call the table ("a league table"), command the command to
// run again; code is the exit code for err.
func fill(ctx context.Context, c *client.Client, base config.Value, st *state.State, log io.Writer, pool []client.Entry,
	leave map[string]bool, n int, seed uint64, table, command string) (seats []play.Seat, skipped []report.Skip, code int, err error) {
	stopCode := exitOK
	var checking time.Duration // spent checking pool bots, of checkBudget
	var checked []string       // each bot checked, and how long it took
	short := false             // a bot was skipped for this computer's disk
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
		if err := diskShort(st, []client.Entry{e}); err != nil {
			why := "too little disk space for it: " + err.Error()
			short = true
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
	switch {
	case ctx.Err() != nil: // Ctrl-C during the draw, whatever it was doing then
		return nil, nil, exitInterrupted, errors.New("stopped by Ctrl-C")
	case err != nil:
		if stopCode == exitOK { // the pool can't fill the table
			stopCode = exitNetwork
			if short {
				stopCode, err = exitLocal, fmt.Errorf("%w. The disk has too little space for some of them: free some, then run %s again", err, command)
			}
		}
		return nil, nil, stopCode, err
	}
	return seats, skipped, exitOK, nil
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
