package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/version"
)

var retireCmd = command{"retire", "FINGERPRINT [--server URL] [--json]",
	"take a bot you published out of the pool, for good", retire}

const retireUsage = `usage: botpoker retire FINGERPRINT [--server URL] [--json]

Takes one of the bots you have published out of the pool: it is drawn for
no more league tables, and it no longer counts toward the bots a coach
can have there. This cannot be undone, and the same files cannot be
published again: only a changed bot can be published, as a new one.
FINGERPRINT is the bot's, as botpoker bots prints it: its first 12
digits or more. It must match one of your bots and no other, or nothing
is retired. Needs you signed in; not signed in, it shows a sign-in link
and exits 5.`

// retirement is what retire prints with --json: the bot it retired, or
// why it retired nothing.
type retirement struct {
	Fingerprint    string `json:"fingerprint,omitempty"`
	Name           string `json:"name,omitempty"`
	Version        string `json:"version,omitempty"`
	Retired        *bool  `json:"retired,omitempty"`         // nil if the outcome is unknown
	AlreadyRetired bool   `json:"already_retired,omitempty"` // it was before this command
	ActiveBots     *int   `json:"active_bots,omitempty"`
	MaxActiveBots  *int   `json:"max_active_bots,omitempty"`
	Server         string `json:"server,omitempty"`
	Error          string `json:"error,omitempty"`
	// Candidates are the coach's bots the fingerprint could have meant,
	// when it matched none of them (all of them) or more than one (those).
	Candidates     []client.MyBot  `json:"candidates,omitempty"`
	LoginURL       string          `json:"login_url,omitempty"`       // the sign-in link, when it exits 5
	BotpokerUpdate *version.Update `json:"botpoker_update,omitempty"` // how to update, when a newer botpoker is current
}

// unknownRetire is said when the server was asked to retire a bot and
// what it did is not known.
const unknownRetire = "The bot may or may not be retired: botpoker bots shows whether it is. The same command again is safe"

func retire(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags, server, asJSON := serverFlags("retire", true)
	arg, err := parseOne(flags, args, "the bot's fingerprint, as botpoker bots prints it", "fingerprint")
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, retireUsage)
		return exitOK
	}
	var start string
	if err == nil {
		start, err = fingerprintStart(arg)
	}
	if err != nil {
		fmt.Fprintf(stderr, "botpoker retire: %v\n\n%s\n", err, retireUsage)
		return exitUsage
	}
	out := retirement{Retired: new(false)}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "botpoker retire:", err)
		if *asJSON {
			out.Error = err.Error()
			var si *signInError
			if errors.As(err, &si) {
				out.LoginURL = si.link
			}
			out.BotpokerUpdate = u.json()
			printJSON(stdout, out)
		}
		return code
	}
	c, a, code, err := signedInClient(getenv, *server, stderr, u)
	if err != nil {
		return fail(code, err)
	}
	out.Server = a.server
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if a.token == "" {
		return fail(needSignIn(ctx, c, a, false))
	}
	signed := c.WithToken(a.token)

	// The coach's own bots say which one the fingerprint means. Nothing
	// is asked of the server's retire unless it means exactly one.
	bots, err := signed.MyBots(ctx)
	if client.NeedsSignIn(err) {
		return fail(needSignIn(ctx, c, a, true))
	}
	if err != nil {
		return fail(fetchExit(ctx, err, err))
	}
	var meant []client.MyBot
	for _, b := range bots {
		if strings.HasPrefix(b.Fingerprint, start) {
			meant = append(meant, b)
		}
	}
	switch {
	case len(bots) == 0:
		return fail(exitUsage, fmt.Errorf("nothing retired: you have published no bots on %s", a.server))
	case len(meant) == 0:
		out.Candidates = bots
		return fail(exitUsage, fmt.Errorf("nothing retired: none of your bots on %s has a fingerprint starting %s. Your bots:\n%s", a.server, start, listed(bots)))
	case len(meant) > 1:
		out.Candidates = meant
		return fail(exitUsage, fmt.Errorf("nothing retired: %d of your bots on %s have a fingerprint starting %s. Give more of its digits:\n%s", len(meant), a.server, start, listed(meant)))
	}
	bot := meant[0]
	out.Fingerprint, out.Name, out.Version = bot.Fingerprint, bot.Name, bot.Version

	got, err := signed.Retire(ctx, bot.Fingerprint)
	var refused *client.Error
	switch {
	case err != nil && errors.Is(ctx.Err(), context.Canceled):
		out.Retired = nil
		return fail(exitInterrupted, fmt.Errorf("stopped by Ctrl-C while asking the server\n%s", unknownRetire))
	case client.NeedsSignIn(err):
		return fail(needSignIn(ctx, c, a, true))
	case errors.As(err, &refused) && refused.Status/100 == 4:
		return fail(exitNetwork, fmt.Errorf("not retired: the server refused: %s", refused.Message))
	case err != nil: // unreached, a server error, or an answer that can't be read
		out.Retired = nil
		return fail(exitNetwork, fmt.Errorf("%v\n%s", err, unknownRetire))
	}
	out.Retired, out.AlreadyRetired = new(true), !bot.Active
	out.ActiveBots, out.MaxActiveBots = &got.ActiveBots, &got.MaxActiveBots
	if *asJSON {
		out.BotpokerUpdate = u.json()
		printJSON(stdout, out)
		return exitOK
	}
	name := fmt.Sprintf("%s %s, fingerprint %s\n  (in full: %s)\n\n", botlabel.Quote(bot.Name), botlabel.Show(bot.Version), fingerprint.Short(bot.Fingerprint), bot.Fingerprint)
	if out.AlreadyRetired {
		fmt.Fprintf(stdout, "already retired: %sIt was out of the pool on %s before this; nothing changed.\n", name, a.server)
	} else {
		fmt.Fprintf(stdout, "retired %sIt is out of the pool on %s: it is drawn for no more league tables.\n", name, a.server)
	}
	fmt.Fprintln(stdout, "This cannot be undone, and the same files cannot be published again: only\na changed bot can be published, as a new one.")
	fmt.Fprintf(stdout, "You now have %d of the %d bots a coach can have in the pool.\n", got.ActiveBots, got.MaxActiveBots)
	return exitOK
}

// fingerprintLen is how many hex digits a whole fingerprint has.
const fingerprintLen = 64

// fingerprintStart reads arg as the start of a fingerprint, or all of
// one: at least the digits botpoker shows of a fingerprint, in either
// case. Fewer could match a bot by accident.
func fingerprintStart(arg string) (string, error) {
	s := strings.ToLower(arg)
	hex := strings.Trim(s, "0123456789abcdef") == ""
	if !hex || len(s) < fingerprint.ShortLen || len(s) > fingerprintLen {
		return "", fmt.Errorf("%q is not a fingerprint as botpoker bots prints it: %d to %d hex digits", arg, fingerprint.ShortLen, fingerprintLen)
	}
	return s, nil
}

// listed is bots one to a line, each with its whole fingerprint.
func listed(bots []client.MyBot) string {
	var b strings.Builder
	for i, bot := range bots {
		state := "retired"
		if bot.Active {
			state = "in the pool"
		}
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "  %s  %s %s, %s", bot.Fingerprint, botlabel.Quote(bot.Name), botlabel.Show(bot.Version), state)
	}
	return b.String()
}
