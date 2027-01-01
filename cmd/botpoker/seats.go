package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/decide"
	"github.com/open-bot-poker-league/botpoker/internal/figures"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/room"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// freeMemory is the memory this computer has now.
var freeMemory = room.Read

// errClosed ends the play of a session that has closed on the server.
var errClosed = errors.New("the server has closed this session")

// play plays the tables left of the open session, and sends each as it ends.
// Whatever stops it, what is saved stays.
func (s *sessionRun) play(ctx context.Context, v view) error {
	sess, here := *v.open, *v.here
	if here.Ticket == nil {
		if err := s.saveTicket(sess); err != nil {
			return err
		}
	}
	run := state.RunIn(filepath.Dir(here.File))
	runLog, err := os.OpenFile(run.Log, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer runLog.Close()
	console := s.log
	defer func() { s.log = console }()
	s.log = &lockedWriter{w: io.MultiWriter(runLog, console)}

	st := s.standing(v)
	if s.command == decide.League {
		fmt.Fprintf(s.log, "Session %s for %s: %d tables, open until %s.\n", sess.ID, st.bot(), len(sess.Tables), clock(sess.ExpiresAt))
	} else {
		fmt.Fprintf(s.log, "Going on with session %s, with the saved copy of %s: %s.\n", sess.ID, st.bot(), left(len(st.canPlay)))
	}
	seats, err := s.seats(ctx, sess, here.PlayFormat != 0)
	if err != nil {
		return err
	}
	if err := saveWords(s.db, sess, false); err != nil { // tables sent from a copy of this folder aren't played again
		return err
	}

	// playing ends with ctx, and also when the session closes or a file here
	// fails: context.Cause says which.
	playing, end := context.WithCancelCause(ctx)
	defer end(nil)
	var uploads sync.WaitGroup
	res, playErr := play.Tables(playing, seats, play.TablesOptions{
		DB: s.db, Log: s.log, OutputDir: run.Dir, Parallel: room.Threads(), Memory: freeMemory,
		Upload: func(tr play.TableResult) ([]byte, error) { return uploadOf(tr, seats, s.log) },
		Starting: func() { // this computer's clock may be ahead, so the server says whether the time is up
			if time.Now().Before(sess.ExpiresAt) {
				return
			}
			if cur, open, err := s.signed.CurrentSession(playing); err == nil && (!open || cur.ID != sess.ID) {
				end(errClosed)
			}
		},
	}, func(tr play.TableResult) {
		uploads.Go(func() {
			closed, err := s.sendTable(ctx, sess.ID, tr.Table, uploadWaits)
			if closed {
				err = errClosed
			}
			if err != nil {
				end(err)
			}
		})
	})
	uploads.Wait()
	for _, t := range res.Tables {
		if t.State == sessiondb.ToPlay && t.Why != "" {
			fmt.Fprintf(s.log, "Table %d still has to be finished: %s\n", t.Table, t.Why)
			s.why[t.Table] = t.Why
			s.trouble = &stop{code: exitLocal, err: errors.New("not every table was finished"), show: true}
		}
	}
	s.stopped = res.Stopped
	cause := context.Cause(playing)
	switch {
	case errors.Is(cause, errClosed):
		return nil // the next look says so
	case ctx.Err() != nil:
		s.reportOpen(here.File, sess)
		st := interrupted()
		st.err = fmt.Errorf("%w. Every hand played is saved. To go on: %s", st.err, s.typed("resume"))
		return st
	case playErr != nil:
		code, err := playExit(playErr)
		return &stop{code: code, err: fmt.Errorf("%w\nNo hand that is saved is lost. If the disk is full, free some space first, and then: %s", err, s.typed("resume"))}
	case cause != nil:
		return cause
	case res.NoRoom != nil:
		s.trouble = &stop{code: exitLocal, err: fmt.Errorf("not enough memory: %w. No bot is to blame. Close other programs first", res.NoRoom), show: true}
	}
	s.reportOpen(here.File, sess)
	return nil
}

// reportOpen writes the report of a session that this command leaves open, if
// it does: Settle writes a closed one's.
func (s *sessionRun) reportOpen(file string, sess client.Session) {
	ctx, cancel := context.WithTimeout(context.Background(), uploadTimeout)
	defer cancel()
	cur, open, err := s.signed.CurrentSession(ctx)
	if err == nil {
		if !open || cur.ID != sess.ID {
			return
		}
		sess = cur
	}
	s.closeDB()
	if err := s.report(file, sess, false); err != nil {
		fmt.Fprintf(s.log, "The report could not be written: %v\n", err)
	}
}

func left(n int) string {
	if n == 1 {
		return "1 table is left"
	}
	return fmt.Sprintf("%d tables are left", n)
}

// seats are the open session's six bots, the coach's first. The first time it
// also decides, for every later run too, what each may use and which sit out,
// and prepares the file with it.
func (s *sessionRun) seats(ctx context.Context, sess client.Session, prepared bool) ([]play.Seat, error) {
	mine, err := s.kept(sess.Challenger)
	if err != nil {
		return nil, err
	}
	var saved []sessiondb.Bot
	if prepared {
		if _, saved, _, err = s.db.Plan(); err != nil {
			return nil, err
		}
	}
	var download []client.Entry
	for i, b := range sess.Bots[1:] {
		if !prepared || saved[i+1].OutWhy == "" {
			download = append(download, entryOf(b))
		}
	}
	if err := diskShort(s.st, download); err != nil {
		return nil, &stop{code: exitLocal, show: true, err: fmt.Errorf("too little disk space for your opponents' files: %w. Nothing was downloaded or played. Your session stays open until %s: free some space, then go on with %s",
			err, clock(sess.ExpiresAt), s.typed("resume"))}
	}
	seats := make([]play.Seat, len(sess.Bots))
	for i, b := range sess.Bots {
		seat := play.Seat{Label: b.Name, Version: b.Version, Fingerprint: b.Fingerprint, Memory: limits.MemoryLimit(sess.MemoryPeaks[b.Fingerprint], b.DataBytes)}
		if prepared {
			seat.Memory, seat.Unavailable, seat.UnavailableKind = uint64(saved[i].Memory), saved[i].OutWhy, arena.FaultKind(saved[i].OutKind)
		}
		switch {
		case i == 0:
			seat.Own, seat.WasmPath, seat.DataDir = true, mine.Wasm, mine.Data
			if seat.Listing, err = session.List(mine.Wasm, mine.Data); err != nil {
				return nil, err
			}
		case seat.Unavailable == "":
			if seat, err = s.defender(ctx, b, seat, !prepared); err != nil {
				return nil, err
			}
		}
		seats[i] = seat
	}
	if prepared {
		return seats, nil
	}
	bots, tables := make([]sessiondb.Bot, len(seats)), make([]sessiondb.Table, len(sess.Tables))
	for i, b := range seats {
		bots[i] = sessiondb.Bot{Fingerprint: b.Fingerprint, Name: b.Label, Version: b.Version, Own: b.Own, Memory: int64(b.Memory), OutKind: string(b.UnavailableKind), OutWhy: b.Unavailable}
	}
	for i, t := range sess.Tables {
		tables[i] = sessiondb.Table{Table: t.N, Seed: t.Seed, Hands: t.Hands}
		for _, fp := range t.Seats {
			tables[i].Chairs = append(tables[i].Chairs, slices.IndexFunc(seats, func(b play.Seat) bool { return b.Fingerprint == fp }))
		}
	}
	return seats, s.db.Prepare(play.PlayFormat, bots, tables)
}

// entryOf is b as the pool would list it.
func entryOf(b client.SessionBot) client.Entry {
	return client.Entry{Fingerprint: b.Fingerprint, Name: b.Name, Version: b.Version, WasmBytes: b.WasmBytes, DataBytes: b.DataBytes}
}

// retryAfter is how long defender waits before it tries a bot again.
var retryAfter = 5 * time.Second

// defender downloads b, one of the session's defenders, for seat, and, if check
// is set, sees that it loads here. A step that fails is tried once more, as the
// server or this computer may have been busy. A bot that then won't load, by
// its own doing, sits out: its Seat is Unavailable, why. Any other failure is
// not the bot's, and ends the command with nothing played.
func (s *sessionRun) defender(ctx context.Context, b client.SessionBot, seat play.Seat, check bool) (play.Seat, error) {
	who := botlabel.Quote(b.Name) + " " + botlabel.Show(b.Version)
	d := s.tryDefender(ctx, b, seat, check)
	for failed := map[string]bool{}; ctx.Err() == nil && d.why != "" && !client.Gone(d.err) && !failed[d.step]; {
		failed[d.step] = true
		fmt.Fprintf(s.log, "  %s: trying once more: %s\n", who, d.why)
		select {
		case <-ctx.Done():
		case <-time.After(retryAfter):
			d = s.tryDefender(ctx, b, seat, check)
		}
	}
	switch {
	case ctx.Err() != nil:
		return seat, interrupted()
	case client.Gone(d.err):
		return seat, &stop{code: exitNetwork, show: true, err: fmt.Errorf("%s can't be downloaded any more, as the server no longer keeps its files, so the tables left can't be played. No bot is blamed. Please tell us: %s", who, s.typed(`feedback "what happened"`))}
	case d.err != nil:
		return seat, &stop{code: d.code, show: true, err: fmt.Errorf("%s %w. Nothing was played, and your session is kept, with the same opponents", who, d.err)}
	case d.why != "":
		fmt.Fprintf(s.log, "  %s: sits out: %s\n", who, d.why)
	default:
		fmt.Fprintf(s.log, "  %s\n", who)
	}
	return d.seat, nil
}

// defenderTry is what a try of defender came to.
type defenderTry struct {
	seat play.Seat
	step string // the step that failed, if one did
	// why is all of why it failed, for the run log alone: it may name this
	// computer's folders or network.
	why  string
	err  error // the failure, if it isn't the bot's own, and its exit code
	code int
}

// tryDefender is one try of defender.
func (s *sessionRun) tryDefender(ctx context.Context, b client.SessionBot, seat play.Seat, check bool) defenderTry {
	failed := func(step string, code int, what string, err error) defenderTry {
		return defenderTry{step: step, why: what + ": " + oneLine(err.Error()), err: fmt.Errorf("%s: %w", what, err), code: code}
	}
	dir, err := s.st.BotDir(b.Fingerprint)
	if err != nil {
		return failed("download", exitLocal, "can't be kept here", err)
	}
	kept, err := s.c.Fetch(ctx, entryOf(b), dir)
	if err != nil {
		code, _ := fetchExit(ctx, err, err)
		return failed("download", code, "could not be downloaded", err)
	}
	seat.WasmPath, seat.DataDir = kept.Wasm, kept.Data
	if seat.Listing, err = session.List(kept.Wasm, kept.Data); err != nil {
		return failed("download", exitLocal, "could not be read here", err)
	}
	if !check {
		return defenderTry{seat: seat}
	}
	err = play.Check(ctx, seat)
	switch {
	case err == nil:
		return defenderTry{seat: seat}
	case errors.Is(err, play.ErrLocal):
		return failed("load", exitLocal, "could not be loaded, which is this computer's trouble and not the bot's", err)
	}
	d := defenderTry{seat: seat, step: "load"}
	d.seat.Unavailable, d.seat.UnavailableKind = "it would not load here", play.FaultNotLoaded
	detail := oneLine(err.Error())
	if stopped := (*play.StartError)(nil); errors.As(err, &stopped) { // the bot's own words, as at a table
		d.seat.Unavailable, d.seat.UnavailableKind = "it would not load here: "+detail, stopped.Fault.Kind
		detail = oneLine(detail + " " + stopped.Local)
	}
	d.why = "it would not load here: " + detail
	return d
}

// hostFault is the text of an uploaded fault that is not the bot's.
const hostFault = "a failure of botpoker or of the computer it ran on, not of the bot"

// crashFault is the text of an uploaded crash, after where it was.
const crashFault = "the process running the bot crashed or stopped answering, twice at the same point"

// uploadOf is a played table as the server takes it: each chair's net over the
// table (its bot's, then any stand-in's), its bot's hands and fault (its text
// cut to what the server takes), and each hand's nets, as JSON. A failure of
// botpoker's or of this computer's goes up as hostFault: its own text may name
// this computer's folders, and is in the run log; a crash's goes up as
// crashFault for the same reason. A seat at fault for a process that something
// else ended (arena.FaultLost) is refused: package session settles on no such
// fault, and the server would rest that bot for it.
//
// tr.Totals go with it if they fit and are what the server takes. If not, log
// says so, and the table goes without them: it counts all the same.
func uploadOf(tr play.TableResult, seats []play.Seat, log io.Writer) ([]byte, error) {
	memory := map[string]uint64{}
	for _, s := range seats {
		memory[s.Fingerprint] = s.Memory
	}
	u := client.TableUpload{Hands: tr.Hands, Nets: tr.Nets, Digest: tr.Digest, SDKVersion: sdk.Version, BotpokerVersion: sdk.Version}
	if u.Nets == nil {
		u.Nets = [][]int{}
	}
	for c, sr := range tr.Seats {
		if sr.FaultKind == string(arena.FaultLost) {
			return nil, fmt.Errorf("table %d blames %s for a process that something else ended", tr.Table, sr.Label)
		}
		var chips int64
		for _, row := range tr.Nets {
			chips += int64(row[c])
		}
		if sr.FaultKind == string(arena.FaultHost) {
			sr.Fault = hostFault
		}
		if at, _, ok := strings.Cut(sr.Fault, ": "); ok && sr.FaultKind == string(arena.FaultCrash) {
			sr.Fault = at + ": " + crashFault
		}
		us := client.UploadSeat{Fingerprint: sr.Fingerprint, Chips: chips, BotHands: sr.Hands, Fault: client.WireFault(sr.Fault), FaultKind: sr.FaultKind, FaultDecision: sr.FaultDecision,
			MemoryLimit: memory[sr.Fingerprint]}
		if sr.Fault != "" {
			us.FaultHand = sr.Hands
		}
		u.Seats = append(u.Seats, us)
	}
	bare, err := json.Marshal(u)
	if err != nil || tr.Totals == nil {
		return bare, err
	}
	with, err := withTotals(u, tr.Totals)
	if err != nil {
		fmt.Fprintf(log, "table %d: it counts, but goes without its figures for the website: %v\n", tr.Table, err)
		return bare, nil
	}
	return with, nil
}

// withTotals is u with a table's figures, as JSON.
func withTotals(u client.TableUpload, t *figures.Table) (body []byte, err error) {
	if u.Figures, err = json.Marshal(t); err != nil {
		return nil, err
	}
	if len(u.Seats) != figures.Seats {
		return nil, fmt.Errorf("%d seats", len(u.Seats))
	}
	var hands [figures.Seats]int
	for c, s := range u.Seats {
		hands[c] = s.BotHands
	}
	if _, err := figures.Read(u.Figures, hands, u.Nets); err != nil {
		return nil, err
	}
	if body, err = json.Marshal(u); err == nil && len(body) > limits.TableUploadBytes {
		err = fmt.Errorf("they make it %d bytes, more than %d", len(body), limits.TableUploadBytes)
	}
	return body, err
}
