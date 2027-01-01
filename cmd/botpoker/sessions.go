package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/decide"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/version"
)

// sessionRun is one league, resume, abandon or status command.
type sessionRun struct {
	name           string
	command        decide.Command // not status's
	wasm, data     string         // league's bot, as named
	asJSON         bool
	stdout, stderr io.Writer
	log            io.Writer // stdout, or stderr when stdout is JSON
	u              *update

	base      config.Value // the server's address, and where it comes from
	c, signed *client.Client
	a         *account
	account   string // who is signed in, by the server's word
	st        *state.State
	started   time.Time

	db      *sessiondb.DB   // the open session's, once looked at
	did     decide.Did      // what this command has tried
	mine    *string         // the ID of the one session that this command works on, "" for none, nil until that is known
	settled map[string]bool // the closed sessions that Settle was tried on
	trouble *stop           // what kept tables from being played, if that is this computer's
	stopped string          // why play ended early, for the report
	over    *ended          // the last session that this command saw close
	result  *report.Results // the last report written

	mu        sync.Mutex     // guards the two below
	refused   map[int]bool   // the open session's tables that the server refused in this command
	uncertain map[int]bool   // uploads that may have reached the league in this command
	why       map[int]string // why a table wasn't finished or sent
}

// stop is why a command ends.
type stop struct {
	code              int
	err               error
	show              bool // with what status shows
	cooldown, resting time.Time
}

func (s *stop) Error() string { return s.err.Error() }
func (s *stop) Unwrap() error { return s.err }

func interrupted() *stop { return &stop{code: exitInterrupted, err: errors.New("stopped by Ctrl-C")} }

// answer is a command's --json object, unless that is a session's report.
type answer struct {
	Error          string          `json:"error,omitempty"`
	LoginURL       string          `json:"login_url,omitempty"`       // the sign-in link, when it exits 5
	Status         *standing       `json:"status,omitempty"`          // status's, and that of a command that can't act
	Last           *ended          `json:"last_session,omitempty"`    // the last one, when none is open, or the one given up
	CooldownUntil  *time.Time      `json:"cooldown_until,omitempty"`  // when a new session can start, if not yet
	RestingUntil   *time.Time      `json:"resting_until,omitempty"`   // when this bot can start one, if it rests
	ResultsPath    string          `json:"results_path,omitempty"`    // the report of a session that stays open
	BotpokerUpdate *version.Update `json:"botpoker_update,omitempty"` // how to update, when a newer botpoker is current
}

// print writes the --json object.
func (s *sessionRun) print(out answer) {
	if s.asJSON {
		out.BotpokerUpdate = s.u.json()
		printJSON(s.stdout, out)
	}
}

// fail ends the command for err, with v shown if err says so.
func (s *sessionRun) fail(ctx context.Context, v *view, err error) int {
	st := &stop{code: exitLocal, err: err}
	errors.As(err, &st)
	fmt.Fprintf(s.stderr, "botpoker %s: %v\n", s.name, st.err)
	out := answer{Error: st.err.Error()}
	if s.result != nil && !s.result.Over {
		out.ResultsPath = s.result.ResultsPath
	}
	var si *signInError
	if errors.As(st.err, &si) {
		out.LoginURL = si.link
	}
	for _, t := range []struct {
		at time.Time
		to **time.Time
	}{{st.cooldown, &out.CooldownUntil}, {st.resting, &out.RestingUntil}} {
		if !t.at.IsZero() {
			*t.to = &t.at
		}
	}
	if st.show {
		if v == nil { // it has moved on since the last look
			now := s.look(ctx)
			v = &now
		}
		fmt.Fprintln(s.log)
		out.Status, out.Last = s.show(ctx, *v)
	}
	s.print(out)
	return st.code
}

// asked is err, from asking the server, as what ends the command.
func (s *sessionRun) asked(ctx context.Context, err error) *stop {
	var code int
	if client.NeedsSignIn(err) {
		code, err = needSignIn(ctx, s.c, s.a, true)
	} else {
		code, err = fetchExit(ctx, err, serverError(err, s.c, s.base))
	}
	return &stop{code: code, err: err}
}

// typed is a command for the coach to type.
func (s *sessionRun) typed(args string) string { return "botpoker " + args + s.a.flag }

func (s *sessionRun) run(getenv func(string) string, server string) int {
	s.started = time.Now()
	var notice io.Writer
	s.stderr = &lockedWriter{w: s.stderr}
	if s.name == "league" || s.name == "resume" {
		notice = s.stderr
	}
	if s.asJSON {
		s.log = s.stderr // serialize the log and the notice on the same writer
	} else {
		s.log = &lockedWriter{w: s.stdout}
	}
	s.settled, s.refused, s.why = map[string]bool{}, map[int]bool{}, map[int]string{}
	ctx, end := interrupts(notice, true)
	defer end()
	if s.name != "status" {
		_, unlock, code, err := beginRun(getenv, true)
		if err != nil {
			return s.fail(ctx, nil, &stop{code: code, err: err})
		}
		defer unlock()
	}
	err := s.signIn(ctx, getenv, server)
	if err != nil {
		return s.fail(ctx, nil, err)
	}
	defer s.closeDB()
	if s.name == "status" {
		v := s.look(ctx)
		out := answer{}
		out.Status, out.Last = s.show(ctx, v)
		if v.err == nil {
			s.print(out)
			return exitOK
		}
		fmt.Fprintf(s.stderr, "botpoker status: %v\n", v.err)
		out.Error = v.err.Error()
		s.print(out)
		return v.err.code
	}
	return s.steps(ctx)
}

// signIn finds the server and who is signed in there, by what is saved here.
func (s *sessionRun) signIn(ctx context.Context, getenv func(string) string, server string) error {
	c, a, code, err := signedInClient(getenv, server, s.stderr, s.u)
	if err != nil {
		return &stop{code: code, err: err}
	}
	s.c, s.a, s.base = c, a, a.base
	if a.token == "" {
		code, err := needSignIn(ctx, c, a, false)
		return &stop{code: code, err: err}
	}
	s.signed = c.WithToken(a.token)
	s.st, err = state.Open(a.home)
	return err
}

// steps takes the steps that package decide gives, until one is a stop.
func (s *sessionRun) steps(ctx context.Context) int {
	for {
		v := s.look(ctx)
		if ctx.Err() != nil {
			return s.fail(ctx, nil, interrupted())
		}
		if s.mine == nil && v.err == nil && s.command != decide.League { // league's is the one it starts
			s.mine = new(string)
			if v.open != nil {
				*s.mine = v.open.ID
			}
		}
		var err error
		step := decide.Next(s.facts(v))
		s.did.Take(step)
		switch step {
		case decide.NoAnswer:
			return s.fail(ctx, &v, v.err)
		case decide.Settle:
			for _, c := range v.closed {
				if err := s.settle(c); err != nil {
					// Only its report and what is saved of it here are at stake.
					fmt.Fprintf(s.log, "What became of session %s could not be saved: %v\n", c.here.ID, err)
				}
			}
		case decide.Start:
			err = s.start(ctx)
		case decide.Send:
			err = s.send(ctx, v)
		case decide.Play:
			err = s.play(ctx, v)
		case decide.Close:
			err = s.giveUp(ctx, v)
		case decide.IsOpen:
			return s.fail(ctx, &v, &stop{code: exitUsage, err: errOpen, show: true})
		case decide.StaysOpen:
			return s.fail(ctx, &v, s.staysOpen(v))
		case decide.Over:
			return s.ends(ctx, v)
		}
		if err != nil {
			return s.fail(ctx, nil, err)
		}
	}
}

// view is how the coach's sessions stand, on the server and here.
type view struct {
	err    *stop           // why the server gave no clear answer; then open is by what is saved here
	open   *client.Session // the open session, with how its tables stand
	here   *sessiondb.Here // its file, nil if it is missing
	closed []closing       // sessions here that have closed, and Settle wasn't tried on
	older  []sessiondb.Here
	others int // sessions here of another account or server that aren't known to have closed
}

type closing struct {
	here sessiondb.Here
	word client.Session // the server's
}

func (s *sessionRun) runs() string { return filepath.Join(s.st.Dir, "runs") }

// look asks the server for the open session, and for each session here that
// isn't known to have closed: only with the account and on the server that
// started it, as another's "no such session" says nothing.
func (s *sessionRun) look(ctx context.Context) (v view) {
	all, err := sessiondb.List(s.runs())
	if err != nil {
		v.err = &stop{code: exitLocal, err: err}
		return v
	}
	if err := s.ask(ctx, all, &v); err != nil {
		v = s.saved(all)
		v.err = err
	}
	if v.here == nil {
		return v
	}
	if v.here.Bad == nil && s.db == nil {
		// The whole file is checked, so that every command says the same of it.
		s.db, v.here.Bad = sessiondb.Open(v.here.File)
		if errors.Is(v.here.Bad, sessiondb.ErrDamaged) { // what List read of it isn't trusted either
			v.here.Tables = nil
		}
	}
	if errors.Is(v.here.Bad, sessiondb.ErrDamaged) {
		// Closing a file drops every lock that this process has on it, SQLite's too.
		s.closeDB()
		if err := readThrough(v.here.File); err != nil {
			v.here.Bad = err
		}
	}
	if v.unopened() {
		then := fmt.Sprintf("fix that and run the command again. If it can't be fixed, move the folder %s out of %s: then %s gives the session up, without the tables that weren't sent",
			filepath.Base(filepath.Dir(v.here.File)), s.runs(), s.typed("abandon"))
		switch {
		case errors.Is(v.here.Bad, sessiondb.ErrBusy):
			then = "try again once that program lets go of it"
		case errors.Is(v.here.Bad, sessiondb.ErrNewer):
			then = "update botpoker to go on with it"
		}
		v.err = &stop{code: exitLocal, err: fmt.Errorf("%w. The session was left as it is: %s", v.here.Bad, then)}
	}
	return v
}

// readThrough reads a session's file and its write-ahead log, if it has one, to
// their ends. SQLite can call a file damaged that the disk can't read: only one
// that reads through is. A variable for the tests, as no read fails there.
var readThrough = func(file string) error {
	for _, path := range []string{file, file + "-wal"} {
		f, err := os.Open(path)
		if path != file && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// unopened is whether the open session's file is here and couldn't be opened,
// for a reason that says nothing against what is in it: it is locked, the disk
// is full, it may not be read. Then no command does anything, as finished
// tables may be in it. Only a damaged file is given up.
func (v view) unopened() bool {
	return v.here != nil && v.here.Bad != nil && !errors.Is(v.here.Bad, sessiondb.ErrDamaged)
}

func (s *sessionRun) ask(ctx context.Context, all []sessiondb.Here, v *view) *stop {
	lost := func(err error) *stop {
		st := s.asked(ctx, err)
		st.show = st.code == exitNetwork
		return st
	}
	if s.account == "" {
		me, err := s.signed.Me(ctx)
		if err != nil {
			return lost(err)
		}
		if up, below := s.u.versions.Below(); below && s.name != "status" {
			return &stop{code: exitNetwork, err: fmt.Errorf("botpoker %s is older than %s, the oldest botpoker %s takes tables from. To update, %s", up.Version, up.Minimum, s.c.Base(), up.Steps)}
		}
		if s.account = me.Account; s.account == "" {
			return &stop{code: exitNetwork, err: fmt.Errorf("the server at %s doesn't say which account you are signed in to", s.c.Base())}
		}
	}
	cur, open, err := s.signed.CurrentSession(ctx)
	if err != nil {
		return lost(err)
	}
	if open {
		v.open = &cur
	}
	for _, h := range all {
		switch {
		case v.open != nil && h.ID == v.open.ID:
			v.here = &h
		case h.Bad != nil: // that it is open, the server says
		case h.Server != s.c.Base() || h.Account != s.account:
			if !h.Closed {
				v.others++
			}
		case h.Closed || s.settled[h.ID]:
			v.older = append(v.older, h)
		default:
			word, err := s.signed.OwnSession(ctx, h.ID)
			switch {
			case errors.Is(err, client.ErrNoSession), errors.Is(err, client.ErrNotYours): // its start never got there
			case err != nil:
				return lost(err)
			case word.State != "open":
				v.closed = append(v.closed, closing{h, word})
			case v.open == nil: // it started between the two questions
				v.open, v.here = &word, &h
			}
		}
	}
	return nil
}

// saved is what is known without the server: the newest session of it here
// that isn't known to have closed.
func (s *sessionRun) saved(all []sessiondb.Here) (v view) {
	for _, h := range slices.Backward(all) {
		if h.Bad != nil || h.Closed || h.Server != s.c.Base() || s.account != "" && h.Account != s.account {
			continue
		}
		v.here, v.open = &h, &client.Session{ID: h.ID, Challenger: h.Challenger}
		if h.Ticket == nil || json.Unmarshal(h.Ticket, v.open) != nil {
			return v
		}
		at := states(h)
		for i, t := range v.open.Tables {
			v.open.Tables[i].Status = "issued"
			if at[t.N].State == sessiondb.Counted || at[t.N].State == sessiondb.Other {
				v.open.Tables[i].Status = "returned"
			}
		}
		return v
	}
	return v
}

// states are the tables of h, by number.
func states(h sessiondb.Here) map[int]sessiondb.TableState {
	at := map[int]sessiondb.TableState{}
	for _, t := range h.Tables {
		at[t.Table] = t
	}
	return at
}

func (s *sessionRun) facts(v view) decide.Facts {
	f := decide.Facts{Command: s.command, Answered: v.err == nil, Closed: len(v.closed) > 0, Did: s.did}
	// Another session may have been opened since, on another computer, once this
	// command's had closed: that one isn't touched.
	if v.open == nil || s.mine != nil && v.open.ID != *s.mine {
		return f
	}
	f.Open = &decide.Open{Here: decide.Saved}
	switch {
	case v.here == nil:
		f.Open.Here = decide.Missing
	case v.here.Bad != nil:
		f.Open.Here = decide.Unreadable
	}
	st := s.standing(v)
	f.Open.ToPlay = len(st.canPlay) > 0
	f.Open.Unsent = slices.ContainsFunc(st.Unsent, func(n int) bool { return !s.refused[n] })
	return f
}

// closeDB closes the open session's file, if it is open.
func (s *sessionRun) closeDB() {
	if s.db != nil {
		s.db.Close()
		s.db = nil
	}
}

// settle saves the server's word on every table of a closed session, and
// writes its report.
func (s *sessionRun) settle(c closing) error {
	s.settled[c.here.ID] = true
	s.closeDB()
	if s.over == nil || s.over.Session != c.here.ID { // else giveUp has said so
		s.over = endOf(c.word)
		fmt.Fprintf(s.log, "Session %s is over: %s.\n", s.over.Session, s.over.counts())
	}
	s.result = nil
	db, err := sessiondb.Open(c.here.File)
	if err != nil {
		return err
	}
	defer db.Close()
	if c.here.Ticket == nil {
		b, err := json.Marshal(c.word.Ticket())
		if err == nil {
			err = db.SaveTicket(b)
		}
		if err != nil {
			return err
		}
	}
	// Closed is saved last: after a kill before that, the next command does this again.
	if err := saveWords(db, c.word, true); err != nil {
		return err
	}
	if err := s.report(c.here.File, c.word, true); err != nil {
		return err
	}
	return db.Settle(true)
}

// saveWords saves the server's word on each table that has none here: those
// returned, whichever computer sent them, and once the session is over the rest.
func saveWords(db *sessiondb.DB, sess client.Session, over bool) error {
	here, err := db.Here()
	if err != nil {
		return err
	}
	saved, err := db.Results()
	if err != nil {
		return err
	}
	var words []sessiondb.Word
	at := states(here)
	for _, t := range sess.Tables {
		switch at[t.N].State {
		case "", sessiondb.Counted, sessiondb.Other, sessiondb.Missing:
			continue // it was never prepared, or has its word
		}
		if !over && t.Status != "returned" {
			continue
		}
		w := sessiondb.Word{Table: t.N, State: sessiondb.Missing}
		if t.Status == "returned" {
			w.State = sessiondb.Other
			if sameUpload(t, saved[t.N].Upload) {
				w.State = sessiondb.Counted
			}
		}
		if w.Answer, err = json.Marshal(t); err != nil {
			return err
		}
		words = append(words, w)
	}
	return db.Settle(false, words...)
}

// sameUpload identifies our saved result in a table-specific league answer.
func sameUpload(t client.Ticket, upload []byte) bool {
	sum := sha256.Sum256(upload)
	return hex.EncodeToString(sum[:]) == t.BodySHA256
}

// giveUp closes the open session.
func (s *sessionRun) giveUp(ctx context.Context, v view) error {
	got, err := s.signed.Abandon(ctx, v.open.ID)
	if err != nil {
		st := s.asked(ctx, err)
		if !client.NeedsSignIn(err) {
			st.err = fmt.Errorf("%w\nWhether the session is closed isn't known: %s says so", st.err, s.typed("status"))
		}
		return st
	}
	total := len(v.open.Tables)
	s.over = &ended{Session: v.open.ID, ClosedAt: time.Now(), Counted: total - got.Missing, Missing: got.Missing, cooldown: got.CooldownUntil}
	fmt.Fprintf(s.log, "Session %s is closed: %s.\n", v.open.ID, s.over.counts())
	if !got.CooldownUntil.IsZero() {
		fmt.Fprintf(s.log, "You can start a new one at %s.\n", clock(got.CooldownUntil))
	}
	return nil
}

// staysOpen is why this command can do no more for the open session.
func (s *sessionRun) staysOpen(v view) *stop {
	unsent := s.standing(v).Unsent
	if again := slices.DeleteFunc(slices.Clone(unsent), func(n int) bool { return s.refused[n] }); len(again) > 0 {
		unsent = again // the refused ones keep nothing open
	}
	uncertain := slices.IndexFunc(unsent, func(n int) bool { return s.uncertain[n] })
	out := &stop{code: exitNetwork, show: true}
	switch {
	case s.command == decide.Abandon && s.did.Close:
		out.err = errors.New("the server closed the session, and still has it open. Try again later")
	case s.command == decide.Abandon && uncertain >= 0:
		n := unsent[uncertain]
		out.err = fmt.Errorf("nothing was given up; table %d is %s. Try again later", n, s.why[n])
	case s.command == decide.Abandon:
		out.err = fmt.Errorf("nothing was given up, as %s can't be sent now: %s. Try again later", theTables(unsent), s.why[unsent[0]])
	case s.trouble != nil:
		return s.trouble
	case !s.did.Play && !s.did.Send:
		out.code, out.err = exitLocal, errors.New("nothing was played")
		if v.here == nil {
			out.code = exitUsage
		}
	case uncertain >= 0:
		n := unsent[uncertain]
		out.err = fmt.Errorf("table %d is %s", n, s.why[n])
	case len(unsent) > 0:
		out.err = fmt.Errorf("%s %s played but not sent: %s", theTables(unsent), isAre(len(unsent)), s.why[unsent[0]])
	default:
		out.code, out.err = exitLocal, errors.New("not every table could be played")
	}
	return out
}

// ends is a command's end with no session open.
func (s *sessionRun) ends(ctx context.Context, v view) int {
	if v.open != nil {
		fmt.Fprintf(s.log, "Another session has been opened since, and it was left alone: %s shows it.\n", s.typed("status"))
	}
	switch {
	case s.over != nil && (v.open != nil || s.did != (decide.Did{})): // it closed as this command worked on it
	case s.command == decide.Abandon:
		fmt.Fprintln(s.log, "There is nothing to give up.")
		_, last := s.show(ctx, v)
		s.print(answer{Last: last})
		return exitOK
	default:
		return s.fail(ctx, &v, &stop{code: exitUsage, err: errors.New("there is no session to go on with"), show: true})
	}
	if s.command == decide.Abandon {
		out := answer{Last: s.over}
		if !s.over.cooldown.IsZero() {
			out.CooldownUntil = &s.over.cooldown
		}
		s.print(out)
		return exitOK
	}
	if s.result == nil { // settle has said why
		s.print(answer{Error: "the session's report could not be written", Last: s.over})
		return exitLocal
	}
	if s.asJSON {
		s.result.BotpokerUpdate = s.u.json()
		if err := report.JSON(s.stdout, *s.result); err != nil {
			return s.fail(ctx, nil, err)
		}
	}
	switch {
	case s.over.Missing > 0 || slices.ContainsFunc(s.result.Tables, func(t report.Table) bool { return !t.Uploaded }):
		return exitNetwork
	case s.result.Seats[0].Fault != "":
		return exitBot
	}
	return exitOK
}

// lockedWriter is a log that the tables and the uploads write to at once.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// uploadWaits are the waits between tries of a table's upload that failed for a
// reason another try may not meet: the server not reached, or its 5xx or 429.
var uploadWaits = []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second}

// uploadTimeout bounds each try.
var uploadTimeout = 30 * time.Second

// send sends every played table that the server doesn't have, one by one:
// one that fails keeps none of the others back.
func (s *sessionRun) send(ctx context.Context, v view) error {
	waits := uploadWaits[:min(1, len(uploadWaits))]
	for _, n := range s.standing(v).Unsent {
		closed, err := s.sendTable(ctx, v.open.ID, n, waits)
		if err != nil || closed || ctx.Err() != nil {
			return err
		}
		if s.why[n] != "" && !s.refused[n] {
			waits = nil // it may be the server: one try for each of the rest
		}
	}
	return nil
}

// sendTable sends table n's saved bytes, and saves that they count. closed is
// whether the session has closed without them. The error is this computer's.
func (s *sessionRun) sendTable(ctx context.Context, id string, n int, waits []time.Duration) (closed bool, err error) {
	body, err := s.db.Upload(n)
	if err != nil {
		return false, err
	}
	note := func(why string, refused, unknown bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.why[n], s.refused[n] = why, refused
		if unknown {
			if s.uncertain == nil {
				s.uncertain = make(map[int]bool)
			}
			s.uncertain[n] = true
		} else {
			delete(s.uncertain, n)
		}
	}
	// Keep the earlier diagnostic if this command tries the same saved
	// table again after playing, without storing any new session state.
	s.mu.Lock()
	unknown := s.uncertain[n]
	s.mu.Unlock()
	withUncertainty := func(why string) string {
		if unknown {
			return report.UploadUnknown + why
		}
		return why
	}
	say := func(format string, a ...any) { fmt.Fprintf(s.log, "Table %d: "+format+"\n", append([]any{n}, a...)...) }
	for try := 0; ; try++ {
		if ctx.Err() != nil {
			note(withUncertainty("stopped by Ctrl-C"), false, unknown)
			return false, nil
		}
		// A try under way at a Ctrl-C ends first, and is the last.
		tryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), uploadTimeout)
		err := s.signed.UploadTable(tryCtx, id, n, body)
		cancel()
		var no *client.Error
		errors.As(err, &no)
		mark := client.Refusal(err)
		refused := mark == "bad_table"
		switch {
		case err == nil:
			say("sent.")
			note("", false, false)
			return false, s.db.Settle(false, sessiondb.Word{Table: n, State: sessiondb.Counted})
		case mark == "too_late":
			say("too late, the session has closed.")
			note("it came too late", false, false)
			return true, nil
		case mark == "returned":
			say("the league has another result for it, which counts.")
			note("", false, false)
			return false, s.db.Settle(false, sessiondb.Word{Table: n, State: sessiondb.Other, Answer: no.Body})
		case client.NeedsSignIn(err):
			err = fmt.Errorf("the server no longer takes your sign-in; %s signs in again", s.typed("login"))
		case no != nil && no.Status == http.StatusUpgradeRequired:
		case refused:
			if s.command == decide.Abandon {
				say("the league refused it, so it is given up too. Its answer: %s", no.Message)
			} else {
				say("the league refused it. It stays saved. Please tell us: %s\nIts answer: %s", s.typed(`feedback "what happened"`), no.Message)
			}
			err = fmt.Errorf("the league refused it: %s", no.Message)
		default:
			// A 4xx rejects this try, without settling an earlier one.
			if no == nil || no.Status/100 != 4 {
				unknown = unknown || !errors.Is(err, client.ErrUnreachable) || errors.Is(err, client.ErrTableAnswerLost)
			}
			if try < len(waits) {
				select {
				case <-time.After(waits[try]):
					continue
				case <-ctx.Done():
				}
			}
		}
		why := err.Error()
		if !refused {
			if unknown {
				why = withUncertainty(why)
				say("%s", why)
			} else {
				say("not sent, but saved: %s", why)
			}
		}
		note(why, refused, unknown && !refused)
		return false, nil
	}
}
