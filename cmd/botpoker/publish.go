package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/botcheck"
	"github.com/open-bot-poker-league/botpoker/internal/bothelper"
	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/health"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/version"
)

var publishCmd = command{"publish", "mybot.wasm --name N --version V [--data dir] [--anyway]",
	"check your bot and publish it, for anyone to download and play", publish}

const publishUsage = `usage: botpoker publish mybot.wasm --name N --version V [--data dir] [--server URL] [--json] [--anyway]

Checks the bot on this computer, then uploads it and its data to the
server, where it is published: anyone who uses the server can download
it and play against it. A bot is published once; publishing it again is
refused. If you have a bot of the same name in the league, this one
replaces it: the old one is retired, which cannot be undone. If a local
check warns (your bot stopped or its decisions failed as it played, say),
nothing is uploaded unless you use --anyway. It does not bypass failed
checks.
` + publishLabelHelp + `
The coach is the one you are signed in as. Not signed in, it shows a
sign-in link and exits 5.`

const publishLabelHelp = "--name is " + botlabel.NameRule + ". --version is " + botlabel.VersionRule + "."

// published is what publish prints with --json: the bot's entry, or why
// not. Its keys are the server's entry's, shared_at among them.
type published struct {
	Fingerprint    string          `json:"fingerprint,omitempty"`
	Name           string          `json:"name,omitempty"`
	Version        string          `json:"version,omitempty"`
	Coach          string          `json:"coach,omitempty"`
	PublishedAt    *time.Time      `json:"shared_at,omitempty"`
	WasmBytes      int64           `json:"wasm_bytes,omitempty"`
	DataBytes      int64           `json:"data_bytes,omitempty"`
	MemoryPeak     int64           `json:"memory_peak,omitempty"` // the most memory it held in the check; absent if that isn't known
	Server         string          `json:"server,omitempty"`
	Error          string          `json:"error,omitempty"`
	Existing       *client.Entry   `json:"existing,omitempty"`        // the earlier publish, when this one is refused as a repeat
	Retired        bool            `json:"retired,omitempty"`         // that earlier publish has been retired
	RetiredBots    []client.Entry  `json:"retired_bots,omitempty"`    // your bots of the same name, retired as this one was published
	LoginURL       string          `json:"login_url,omitempty"`       // the sign-in link, when it exits 5
	BotpokerUpdate *version.Update `json:"botpoker_update,omitempty"` // how to update, when a newer botpoker is current
}

func publish(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags := flag.NewFlagSet("publish", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	data := flags.String("data", "", "the bot's data folder")
	name := flags.String("name", "", "the bot's name")
	version := flags.String("version", "", "the bot's version")
	server := flags.String("server", "", "the server's address")
	asJSON := flags.Bool("json", false, "print one JSON object instead of a log")
	anyway := flags.Bool("anyway", false, "upload even if the local checks warn")
	wasm, err := parse(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, publishUsage)
		return exitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "botpoker publish: %v\n\n%s\n", err, publishUsage)
		return exitUsage
	}

	// log is the human run log: on stdout, or on stderr when stdout is JSON.
	stderr = &lockedWriter{w: stderr}
	log, out := stdout, published{}
	if *asJSON {
		log = stderr
	}
	finish := func(code int, err error) int {
		if err != nil {
			out.Error = err.Error()
			var si *signInError
			if errors.As(err, &si) {
				out.LoginURL = si.link
			}
			fmt.Fprintln(stderr, "botpoker publish:", err)
		}
		if *asJSON {
			out.BotpokerUpdate = u.json()
			printJSON(stdout, out)
		}
		return code
	}

	home, unlock, code, err := beginRun(getenv, false)
	if err != nil {
		return finish(code, err)
	}
	defer unlock()
	cfg, err := loadConfig(home, stderr)
	if err != nil {
		return finish(local(err, exitUsage), err) // unreadable, or not settings
	}
	meta := client.Meta{Name: *name, Version: *version}
	var missing []string
	for _, m := range []struct{ flag, value string }{{"--name", meta.Name}, {"--version", meta.Version}} {
		if m.value == "" {
			missing = append(missing, m.flag)
		}
	}
	if len(missing) > 0 {
		return finish(exitUsage, fmt.Errorf("give %s: %s The coach is the one you are signed in as", and(missing), publishLabelHelp))
	}
	if err := botlabel.CheckName(meta.Name); err != nil {
		return finish(exitUsage, fmt.Errorf("--name: %w. Nothing was uploaded", err))
	}
	if err := botlabel.CheckVersion(meta.Version); err != nil {
		return finish(exitUsage, fmt.Errorf("--version: %w. Nothing was uploaded", err))
	}
	base := cfg.ServerURL(*server, getenv)
	c, err := u.client(base.Value)
	if err != nil {
		return finish(exitUsage, fmt.Errorf("%v (the server comes from %s)", err, base.From))
	}
	out.Server = c.Base()
	a, code, err := signIn(getenv, home, c.Base())
	if err != nil {
		return finish(code, err)
	}
	a.flag = serverFlag(base)

	// Ctrl-C stops the compile and the upload, and publish exits 130.
	ctx, stop := interrupts(stderr, false)
	defer stop()
	interrupted := errors.New("stopped by Ctrl-C")

	// Signed in? Asked first, before the checks take their time.
	if a.token == "" {
		return finish(needSignIn(ctx, c, a, false))
	}

	// The checks on this computer: the limits, then whether it loads as a
	// six-seat bot and starts beside its data.
	fmt.Fprintf(log, "checking %s\n", wasm)
	print, peak, warnings, problem, err := check(ctx, wasm, *data, log)
	if errors.Is(err, context.Canceled) {
		return finish(exitInterrupted, interrupted)
	}
	if errors.As(err, new(*session.NoMemory)) {
		return finish(exitLocal, fmt.Errorf("not published: %w. Nothing was uploaded. Close other programs and publish again, or publish from a computer with more memory", err))
	}
	if err != nil {
		// A check that failed may be for want of a file too, but not one of the coach's.
		if errors.As(err, new(*botcheck.Failed)) {
			return finish(exitLocal, err)
		}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fingerprint.ErrNotFolder) || errors.Is(err, fingerprint.ErrNotFile) {
			return finish(exitUsage, err) // no such wasm or data folder, or the wrong kind of path
		}
		return finish(exitLocal, err)
	}
	if problem != "" {
		return finish(exitBot, fmt.Errorf("not published: %s", problem))
	}
	meta.Fingerprint, meta.MemoryPeak = print.Hex, peak
	out.Fingerprint = print.Hex

	// Add to the check's warnings here, before the first upload (which may retire
	// an older version). --anyway acknowledges warnings, not errors.
	pathWarning, err := embeddedHomePath(ctx, wasm, *data, print)
	if ctx.Err() != nil {
		return finish(exitInterrupted, interrupted)
	}
	if err != nil {
		return finish(exitLocal, err)
	}
	if pathWarning != "" {
		warnings = append(warnings, pathWarning)
	}
	if hidden := hiddenFiles(print.Files); hidden != "" {
		warnings = append(warnings, hidden)
	}
	for _, warning := range warnings {
		fmt.Fprintln(stderr, "warning:", warning)
	}
	if len(warnings) != 0 && !*anyway {
		return finish(exitBot, errors.New("nothing was uploaded; fix the warning or run publish again with --anyway"))
	}

	fmt.Fprintf(log, "publishing it on %s\n", c.Base())
	signed := c.WithToken(a.token)
	filed, err := signed.Publish(ctx, meta, wasm, *data)
	entry := filed.Entry
	var again *client.PublishedError
	var refused *client.Error
	switch {
	case err != nil && errors.Is(ctx.Err(), context.Canceled):
		return finish(exitInterrupted, fmt.Errorf("%v while sending it\nThe server may or may not have filed the bot. Run the same publish again: it says \"already published\" if it did", interrupted))
	case errors.As(err, &again):
		e := again.Existing
		out.Existing = &e
		if again.Retired {
			out.Retired = true
			return finish(exitNetwork, fmt.Errorf("not published again: this bot is retired. It was published as %s (fingerprint %s) and taken out of the pool, and a retired bot cannot be published again. To play in the league, change the bot and publish it as a new one",
				label(e), botlabel.Escape(fingerprint.Short(e.Fingerprint))))
		}
		return finish(exitNetwork, fmt.Errorf("not published again: this bot is already published, as %s (fingerprint %s); a bot is published once. To play it in the league: %s",
			label(e), botlabel.Escape(fingerprint.Short(e.Fingerprint)), playLine(wasm, *data, base)))
	case errors.Is(err, client.ErrBadReceipt):
		return finish(exitNetwork, fmt.Errorf("%v\nThe server may or may not have filed the bot. Run the same publish again: it says \"already published\" if it did", err))
	case errors.Is(err, client.ErrAnswerLost):
		return finish(exitNetwork, fmt.Errorf("%v\nThe server may or may not have filed the bot. Run the same publish again: it says \"already published\" if it did", err))
	case errors.Is(err, client.ErrUnreachable):
		return finish(exitNetwork, fmt.Errorf("%v\nIs the server at %s running? It comes from %s; set it with --server, %s or botpoker config set server URL", err, c.Base(), base.From, config.ServerEnv))
	case client.RedirectRefused(err):
		return finish(exitNetwork, err)
	case client.NeedsSignIn(err):
		return finish(needSignIn(ctx, c, a, true))
	case err != nil:
		if errors.As(err, &refused) {
			return finish(exitNetwork, fmt.Errorf("the server refused it: %s", refused.Message))
		}
		return finish(exitLocal, err) // a file of the bot's that couldn't be read as it was sent
	}
	out.Name, out.Version, out.Coach, out.PublishedAt = entry.Name, entry.Version, entry.Coach, &entry.PublishedAt
	out.WasmBytes, out.DataBytes, out.MemoryPeak = entry.WasmBytes, entry.DataBytes, entry.MemoryPeak
	fmt.Fprintf(log, "published %s, fingerprint %s\n  (in full: %s)\n\n", label(entry), fingerprint.Short(entry.Fingerprint), entry.Fingerprint)
	fmt.Fprintf(log, "Your bot is now published: anyone who uses %s can download its\nwasm and its data, and play against it.\n", c.Base())
	out.RetiredBots = filed.RetiredBots
	for _, old := range filed.RetiredBots {
		fmt.Fprintf(log, "It replaces your bot of the same name, now retired: %s %s (%s); it is out of the pool.\n", botlabel.Show(old.Name), botlabel.Show(old.Version), botlabel.Escape(fingerprint.Short(old.Fingerprint)))
	}
	if me, err := signed.Me(ctx); err == nil {
		fmt.Fprintf(log, "You have %d of the %d bots a coach can have published.\n", me.ActiveBots, me.MaxActiveBots)
	}
	fmt.Fprintf(log, "To play it in the league: %s\n", playLine(wasm, *data, base))
	return finish(exitOK, nil)
}

// parse parses flags, before and after the one argument (the wasm),
// and returns that argument.
func parse(flags *flag.FlagSet, args []string) (string, error) {
	return parseOne(flags, args, "the bot's wasm file", "wasm file")
}

// parseOne parses flags, before and after the one argument, and returns
// that argument; name is what to ask for when it is missing, one what to
// call it when there are more.
func parseOne(flags *flag.FlagSet, args []string, name, one string) (string, error) {
	named, err := arguments(flags, args)
	switch {
	case err != nil:
		return "", err
	case len(named) == 0:
		return "", errors.New("name " + name)
	case len(named) > 1:
		return "", fmt.Errorf("one %s, not also %q", one, named[1])
	}
	return named[0], nil
}

// arguments are the arguments in args that are no flags, which may stand
// before, between and after the flags. After a "--" there are no flags.
func arguments(flags *flag.FlagSet, args []string) (named []string, err error) {
	for len(args) > 0 {
		arg := args[0]
		if arg == "--" {
			return append(named, args[1:]...), nil
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			named, args = append(named, arg), args[1:]
			continue
		}
		n := 1
		if takesNext(flags, arg) {
			n = min(2, len(args))
		}
		if err := flags.Parse(args[:n]); err != nil {
			return nil, err
		}
		args = args[n:]
	}
	return named, nil
}

// takesNext says whether the flag arg takes the argument after it as its
// value, as flag does.
func takesNext(flags *flag.FlagSet, arg string) bool {
	name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
	f := flags.Lookup(name)
	if f == nil || hasValue {
		return false
	}
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return !ok || !b.IsBoolFlag()
}

// check runs publish's checks on this computer, saying each on log. peak is
// the most memory the bot held as it played, 0 if it stopped.
// warnings are what went wrong as the bot played (it stopped, or its
// decisions failed), for the coach to publish past or not; problem is why
// the bot can't be published at all; err is a failure of the check itself,
// such as a file this computer can't read, or context.Canceled if ctx was
// cancelled while it compiled or played.
func check(ctx context.Context, wasm, data string, log io.Writer) (print fingerprint.Print, peak int64, warnings []string, problem string, err error) {
	print, err = fingerprint.Dir(wasm, data)
	var pathErr *fs.PathError
	switch {
	case errors.Is(err, fingerprint.ErrNotFolder), errors.Is(err, fingerprint.ErrNotFile):
		return print, 0, nil, "", err // a file named as the data folder, or the other way: a usage mistake
	case errors.As(err, &pathErr):
		return print, 0, nil, "", err // a file this computer couldn't read: not the bot's fault
	case err != nil:
		return print, 0, nil, err.Error(), nil // past a limit, a symlink, a bad path
	}
	files := "files"
	if len(print.Files) == 1 {
		files = "file"
	}
	fmt.Fprintf(log, "  within the limits: wasm %s of %s, data %s in %d %s of %s\n",
		size(print.WasmBytes), size(limits.WasmBytes), size(print.DataBytes), len(print.Files), files, size(limits.DataBytes))
	fmt.Fprintf(log, "  fingerprint %s\n", print.Short())

	module, err := os.ReadFile(wasm)
	if err != nil {
		return print, 0, nil, "", err
	}
	// The bot runs in a process of its own, without the coach's token.
	var run *bothelper.Check
	defer func() {
		if run != nil {
			run.Close()
		}
	}()
	_, err = botcheck.CheckWith(ctx, module, func(p *arena.Program) (f *arena.Fault, err error) {
		if run, err = bothelper.NewCheck(ctx, p); err != nil {
			return nil, err
		}
		return run.ABI()
	})
	if ctx.Err() != nil {
		return print, 0, nil, "", ctx.Err()
	}
	if errors.As(err, new(*botcheck.Failed)) {
		return print, 0, nil, "", err
	}
	if err != nil {
		return print, 0, nil, "it does not load as a bot: " + err.Error(), nil
	}
	why, err := botcheck.FitsBeside(ctx, module, uint64(print.DataBytes))
	if ctx.Err() != nil {
		return print, 0, nil, "", ctx.Err()
	}
	if err != nil || why != "" {
		return print, 0, nil, why, err
	}
	fmt.Fprintln(log, "  loads as a six-seat bot, and its memory starts beside its data")

	// A short table against copies of itself: a bot that stops, or whose
	// decisions fail, is caught here, before it is anyone's defender.
	fmt.Fprintf(log, "  playing %d hands against five copies of itself\n", session.MeasureHands)
	m, _, err := run.Measure(print.Hex, data)
	if ctx.Err() != nil {
		return print, 0, nil, "", ctx.Err()
	}
	play.Said(log, "  it", []byte(m.Said))
	var refused *session.Refused
	switch {
	case errors.As(err, &refused):
		return print, 0, nil, refused.Reason, nil
	case err != nil:
		return print, 0, nil, "", err
	}
	if m.Stops > 0 {
		warnings = append(warnings, stopWarning(m))
	}
	if m.Peak > 0 && m.Stops == 0 {
		fmt.Fprintf(log, "  played them, using at most %s of memory\n", size(int64(m.Peak)))
	}
	var h health.Health
	h.Add(1, m.Decisions, m.Errors, m.Illegal, m.FirstError)
	if failed := h.Failed(); failed != "" {
		warnings = append(warnings, fmt.Sprintf("in the check it %s The first: %s", failed, botlabel.Escape(oneLine(h.FirstFailed.Reason))))
	}
	return print, int64(m.Peak), warnings, "", nil
}

// stopWarning is the warning for a bot that stopped in the check: how it
// first stopped, with what that kind of stop means (health.Note), what a
// time limit means if only a later stop was one, and what came of its memory.
func stopWarning(m session.Measurement) string {
	warning := "it stopped in the check " + botlabel.Escape(oneLine(m.FirstStop))
	if m.Stops > 1 {
		warning += fmt.Sprintf(", the first of %d times", m.Stops)
	}
	if note := health.Note(string(m.Stopped)); note != "" {
		warning += ". " + note
	}
	if m.TimedOut && m.Stopped != arena.FaultDeadline {
		warning += ". It ran out of time in the check too. " + health.Note(string(arena.FaultDeadline))
	}
	warning = strings.TrimSuffix(warning, ".")
	switch {
	case m.Short && session.MemoryMayBeWhy(m.Stopped):
		warning += ". This computer was short of memory too, which may be why. Close other programs and publish again before you use --anyway"
	case m.Short:
		warning += ". This computer was short of memory too, so the bot's memory wasn't measured. Close other programs and publish again before you use --anyway"
	case m.Peak > 0:
		warning += fmt.Sprintf(". With --anyway, its memory limit in a League Session comes from the most it used in the check, %s. If it would have used more later, that may be too little", size(int64(m.Peak)))
	}
	return warning
}

// label is how a published bot is named to people: "mybot" 1.0.0 by Ada, on 2026-12-19.
func label(e client.Entry) string {
	return fmt.Sprintf("%s %s by %s, on %s", botlabel.Quote(e.Name), botlabel.Show(e.Version), botlabel.Show(e.Coach), e.PublishedAt.UTC().Format("2006-01-02"))
}

// playLine is the command that plays the bot in the league, for a POSIX
// shell: its paths quoted where they need it, and the server named where
// serverFlag names it.
func playLine(wasm, data string, server config.Value) string {
	return "botpoker league " + quote(wasm) + dataFlag(data) + serverFlag(server)
}

// quote is s as one POSIX shell word: as it is if it holds only
// characters no shell treats specially, else in single quotes.
func quote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789@%+=:,./_-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// local is exitLocal for an error reading or writing a file on this
// computer, else code.
func local(err error, code int) int {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return exitLocal
	}
	return code
}

// and joins words as a list: "a", "a and b", "a, b and c".
func and(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// size is n bytes as people read it.
func size(n int64) string {
	switch {
	case n >= 1<<30 && n%(1<<30) == 0:
		return fmt.Sprintf("%d GiB", n>>30)
	case n >= 1<<20 && n%(1<<20) == 0:
		return fmt.Sprintf("%d MiB", n>>20)
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
