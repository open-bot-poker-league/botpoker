package main

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/decide"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/room"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/sessionid"
	"github.com/open-bot-poker-league/botpoker/internal/shellword"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

var (
	leagueCmd  = command{"league", "mybot.wasm [--data dir]", "play a league session of your published bot", league}
	statusCmd  = command{"status", "", "show your open league session, and what you can do next", status}
	resumeCmd  = command{"resume", "", "play the rest of your open league session", resume}
	abandonCmd = command{"abandon", "", "send what is played of your open league session, and give up the rest", abandon}
)

const leagueUsage = `usage: botpoker league mybot.wasm [--data dir] [--server URL] [--json]

Plays a league session of your bot, already published (botpoker publish),
on this computer. The server issues the session: five other published bots,
the same five at every table, and its tables (20 of 600 hands), each with
its own deal and seating. Several tables play at once, and each is sent as
it ends: its results and each hand's chips, not its hands. An opponent that
would not load here sits out, and a stand-in that checks or folds plays its
chair. So does one for your bot, from a fault to the end of that table.

Every hand is saved on this computer as it is played. If the run stops, from
Ctrl-C, a crash or a lost connection, see where you stand with

  botpoker status

You can have one session open at a time, for a day. With one open, league
plays nothing and shows what status shows. A table not sent in time is
missing: 0 Finish Points, a lower BB/100, and a 30-minute wait.

Ctrl-C stops the tables before their next hand; a second time quits at once.

The session's folder, under runs/, holds session.sqlite (all that botpoker
goes on from), run.log, output-tableN.txt (your bot's stdout and stderr at
table N), results.json, report.html (a page to click through) and summary.md
(the same for an agent).
` + sessionExits

const statusUsage = `usage: botpoker status [--server URL] [--json]

Shows your open league session: how many tables are sent, played and left,
how long it stays open, and the commands you can use next. It changes
nothing. If the server can't be reached, it shows what is saved on this
computer, and exits 3.`

const resumeUsage = `usage: botpoker resume [--server URL] [--json]

Goes on with your open league session: sends what is played, and plays the
rest from the last saved hand. It plays the copy botpoker saved of your bot,
so you can change your bot meanwhile. It never starts a session.
` + sessionExits

const abandonUsage = `usage: botpoker abandon [--server URL] [--json]

Gives up your open league session. It sends what is played first; every
other table is then missing: 0 Finish Points, a lower BB/100, and a 30-minute
wait before your next session. If a played table can't be sent because the
league can't be reached, nothing is given up.

Exit codes: 0 the session is closed, or there was none; 2 usage, or botpoker
is playing here; 3 the server; 4 this computer; 5 sign in first; 130 stopped
by Ctrl-C.`

const sessionExits = `
Exit codes: 0 every table counts; 1 your bot faulted at a table (it was sent
all the same); 2 usage, a session is open already or none is, or botpoker is
playing here; 3 the server, or a table that isn't sent; 4 this computer: a
file could not be read or written, or a table waits or is set aside for a
reason that is no bot's; 5 sign in first; 130 stopped by Ctrl-C.`

func league(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags, server, asJSON := serverFlags("league", true)
	data := flags.String("data", "", "the bot's data folder")
	wasm, err := parse(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, leagueUsage)
		return exitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "botpoker league: %v\n\n%s\n", err, leagueUsage)
		return exitUsage
	}
	return (&sessionRun{name: "league", command: decide.League, wasm: wasm, data: *data, asJSON: *asJSON, stdout: stdout, stderr: stderr, u: u}).run(getenv, *server)
}

func status(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	return noBot("status", statusUsage, 0, getenv, args, stdout, stderr, u)
}

func resume(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	return noBot("resume", resumeUsage, decide.Resume, getenv, args, stdout, stderr, u)
}

func abandon(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	return noBot("abandon", abandonUsage, decide.Abandon, getenv, args, stdout, stderr, u)
}

// noBot is the command name, which takes no bot.
func noBot(name, help string, command decide.Command, getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags, server, asJSON := serverFlags(name, true)
	if code, ok := parseNone(name, help, flags, args, stdout, stderr); !ok {
		return code
	}
	return (&sessionRun{name: name, command: command, asJSON: *asJSON, stdout: stdout, stderr: stderr, u: u}).run(getenv, *server)
}

// startRoom is the free disk space asked for before a new session: one writes
// about 20 MB, and most of this is for what has no limit, as what the coach's
// bot prints. Without room the tables would count as missing.
const startRoom = 200 << 20

// playRoom is the free disk space asked for beside a download: what is played
// then is written too.
const playRoom = 50 << 20

// readDisk is the disk a folder is on.
var readDisk = room.ReadDisk

// diskShort is why bots can't be downloaded: too little room for those of them
// that aren't in st yet. It is nil if there is enough, or if the system doesn't
// say how much there is.
func diskShort(st *state.State, bots []client.Entry) error {
	folder := filepath.Join(st.Dir, "bots")
	d, err := readDisk(folder)
	if err != nil {
		return nil
	}
	enough := func(need int64) bool { return need == 0 || uint64(need)+playRoom <= d.Free }
	need := int64(0)
	for _, b := range bots {
		need += b.WasmBytes + b.DataBytes
	}
	if enough(need) { // a look at every file takes a while: only if it matters
		return nil
	}
	need = 0
	for _, b := range bots {
		dir, err := st.BotDir(b.Fingerprint)
		if err != nil {
			return nil // the download says so
		}
		if _, ok := client.Cached(b, dir); !ok {
			need += b.WasmBytes + b.DataBytes
		}
	}
	if enough(need) {
		return nil
	}
	return &tooFull{need: need + playRoom, free: int64(d.Free), folder: folder}
}

// tooFull is diskShort's error.
type tooFull struct {
	need, free int64
	folder     string
}

func (e *tooFull) Error() string {
	return fmt.Sprintf("%s is needed on the disk that holds %s, and %s is free", size(e.need), e.folder, size(e.free))
}

// start asks for a session with the coach's bot. All that can keep it from
// being played is looked at first, while it costs nothing.
func (s *sessionRun) start(ctx context.Context) error {
	print, err := fingerprint.Dir(s.wasm, s.data)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, fingerprint.ErrNotFolder) || errors.Is(err, fingerprint.ErrNotFile) {
		return &stop{code: exitUsage, err: err}
	}
	if err != nil {
		return &stop{code: local(err, exitBot), err: err}
	}
	pool, err := s.c.Pool(ctx)
	if err != nil {
		return s.asked(ctx, err)
	}
	// Read after the pool: a bot it says is retired is retired.
	owned, err := s.signed.MyBots(ctx)
	if err != nil {
		return s.asked(ctx, err)
	}
	var me client.Entry
	for _, e := range pool {
		if e.Fingerprint == print.Hex {
			me = e
		}
	}
	mine, isMine := own(owned, print.Hex)
	retired := func() error {
		return &stop{code: exitUsage, err: fmt.Errorf("this bot (fingerprint %s) is retired: %s %s is out of the pool on %s, and a league session plays bots in the pool. A retired bot can't be published again; to play, change the bot and publish it as a new one",
			print.Short(), botlabel.Quote(mine.Name), botlabel.Show(mine.Version), s.c.Base())}
	}
	switch {
	case isMine && !mine.Active:
		return retired()
	case me.Fingerprint == "":
		return &stop{code: exitUsage, err: fmt.Errorf("this bot (fingerprint %s) is not published on %s; a league session plays published bots. Publish it first:\n  %s",
			print.Short(), s.c.Base(), s.typed(fmt.Sprintf("publish %s --name N --version V%s", shellword.Quote(s.wasm), dataFlag(s.data))))}
	case !isMine:
		return &stop{code: exitUsage, err: fmt.Errorf("this bot (fingerprint %s) was published on %s by %s, not by the coach you are signed in as; a league session plays your own published bots (%s lists them)",
			print.Short(), s.c.Base(), botlabel.Show(me.Coach), s.typed("bots"))}
	}
	if d, err := readDisk(s.st.Dir); err == nil && d.Free < startRoom {
		return &stop{code: exitLocal, err: fmt.Errorf("a league session may need %s on the disk that holds %s, and %s is free. No session was asked for. Free some space first", size(startRoom), s.st.Dir, size(int64(d.Free)))}
	}
	if err := s.checkMine(ctx, print, me); err != nil {
		return err
	}

	// The file has the start's key before the server hears of it: a start whose
	// answer is lost is found again by the id that it makes.
	raw := make([]byte, 32)
	crand.Read(raw)
	key := hex.EncodeToString(raw)
	id := sessionid.Of(key, s.account)
	s.mine = &id
	run, err := s.st.NewSession(id, time.Now())
	if err != nil {
		return &stop{code: exitLocal, err: err}
	}
	s.db, err = sessiondb.Create(run.DB, sessiondb.Session{ID: id, Server: s.c.Base(), Account: s.account, Challenger: print.Hex, StartKey: key})
	if err != nil {
		return &stop{code: exitLocal, err: fmt.Errorf("no session was asked for: %w", err)}
	}
	sess, err := s.signed.StartSession(ctx, print.Hex, key)
	if err == nil && sess.ID != id {
		err = fmt.Errorf("%w: it is %s, not %s", client.ErrBadSession, sess.ID, id)
	}
	if err != nil {
		mark := client.Refusal(err)
		_, cools := client.CooldownOf(err)
		_, rests := client.RestingOf(err)
		if cools || rests || slices.Contains([]string{"open_session", "retired", "pool"}, mark) { // the league's own word that it started none
			s.closeDB()
			os.RemoveAll(run.Dir)
			if mark == "retired" {
				return retired()
			}
			return s.whyRefused(ctx, err)
		}
		st := s.asked(ctx, err)
		st.err = fmt.Errorf("%w\nWhether the session started isn't known: %s says so", st.err, s.typed("status"))
		return st
	}
	return s.saveTicket(sess)
}

// saveTicket saves the open session as the server issued it.
func (s *sessionRun) saveTicket(sess client.Session) error {
	b, err := json.Marshal(sess.Ticket())
	if err == nil {
		err = s.db.SaveTicket(b)
	}
	if err != nil {
		return &stop{code: exitLocal, err: fmt.Errorf("the league session could not be saved, so nothing was played: %w\nIt is open all the same: %s", err, s.typed("status")), show: true}
	}
	return nil
}

// whyRefused is why the server started no session.
func (s *sessionRun) whyRefused(ctx context.Context, err error) *stop {
	st := s.asked(ctx, err)
	if client.Refusal(err) == "open_session" { // since the look
		return &stop{code: exitUsage, err: errOpen, show: true}
	}
	if until, ok := client.CooldownOf(err); ok {
		st.cooldown = until
		st.err = fmt.Errorf("no league session now: a table of a session of yours went missing at %s, and a coach waits %.0f minutes after a missing table. The next can start at %s",
			clock(until.Add(-limits.SessionCooldown)), limits.SessionCooldown.Minutes(), clock(until))
	}
	st.resting, _ = client.RestingOf(err)
	return st
}

var errOpen = errors.New("no new session was started: you already have one open")

// checkMine makes the copy of the coach's bot that the session plays, so that
// a build meanwhile changes nothing, and sees that it loads here.
func (s *sessionRun) checkMine(ctx context.Context, print fingerprint.Print, me client.Entry) error {
	dir, err := s.st.BotDir(print.Hex)
	if err != nil {
		return &stop{code: exitLocal, err: err}
	}
	kept, err := client.Copy(ctx, print, s.wasm, s.data, dir)
	switch {
	case ctx.Err() != nil:
		return interrupted()
	case errors.Is(err, client.ErrChanged):
		return &stop{code: exitLocal, err: fmt.Errorf("%w, so no session was asked for. If a build was running, let it finish and publish the new bot, or put back the files you published", err)}
	case err != nil:
		return &stop{code: exitLocal, err: fmt.Errorf("a session plays a copy of your bot (%s) kept in %s, and the copy could not be made, so no session was asked for: %w",
			size(print.WasmBytes+print.DataBytes), filepath.Dir(dir), err)}
	}
	seat := play.Seat{Label: me.Name, Version: me.Version, Fingerprint: print.Hex, WasmPath: kept.Wasm, DataDir: kept.Data, Own: true,
		Memory: limits.MemoryLimit(me.MemoryPeak, me.DataBytes)} // as the session will allow it
	err = play.Check(ctx, seat)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return interrupted()
	case errors.Is(err, play.ErrLocal):
		return &stop{code: exitLocal, err: unjudged(seat, err)}
	}
	if allowed := seat.Memory; allowed < session.SeatMemory() && !timedOut(err) {
		seat.Memory = 0
		if play.Check(ctx, seat) == nil { // with all that a seat holds
			return &stop{code: exitBot, err: fmt.Errorf(`your bot would not load with the %s of memory it may use in a league session, so no session was asked for. It does load with more.
That limit is set by the memory it used in the check when it was published. The same files can't be published again, so to raise it change the bot and publish that as a new version, which is checked anew:
  %s
It stopped so: %w`, size(int64(allowed)), s.typed(fmt.Sprintf("publish %s --name N --version V%s", shellword.Quote(s.wasm), dataFlag(s.data))), noted(err))}
		}
		if ctx.Err() != nil {
			return interrupted()
		}
	}
	return &stop{code: exitBot, err: fmt.Errorf("your bot would not load on this computer, so no session was asked for: %w", noted(err))}
}

// own is the one of bots with fingerprint fp, if there is one.
func own(bots []client.MyBot, fp string) (client.MyBot, bool) {
	for _, b := range bots {
		if b.Fingerprint == fp {
			return b, true
		}
	}
	return client.MyBot{}, false
}
