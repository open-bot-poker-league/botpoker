package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/credentials"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/token"
	"github.com/open-bot-poker-league/botpoker/internal/version"
)

var (
	loginCmd  = command{"login", "[--server URL]", "sign in to the league, through a link you open in a browser", login}
	logoutCmd = command{"logout", "[--server URL]", "sign out: the server stops taking this computer's sign-in", logout}
	whoamiCmd = command{"whoami", "[--server URL] [--json]", "show who you are signed in as, and on which server", whoami}
	botsCmd   = command{"bots", "[--server URL] [--json]", "list the bots you have published", botsRun}
)

// Waiting for a sign-in: a poll every pollEvery (or as the server's
// Retry-After asks), until the code's expiry and expiryGrace past it.
const (
	pollEvery   = 2 * time.Second
	expiryGrace = 30 * time.Second
)

// account is a command's sign-in to one server: the credentials file and
// the token it signs in with, if any.
type account struct {
	home, server string
	creds        credentials.File
	token        string
	from         string       // where token came from: TokenEnv, or the file's path
	base         config.Value // the server's address as given, and where it comes from
	flag         string       // the --server flag that finds the server again, if the coach gave one
}

// signIn reads the sign-in for server: $BOTPOKER_TOKEN if set, else the
// credentials file's token. A failure comes with its exit code.
func signIn(getenv func(string) string, home, server string) (*account, int, error) {
	f, err := credentials.Load(home)
	if err != nil {
		return nil, exitLocal, err
	}
	a := &account{home: home, server: server, creds: f}
	if t := getenv(credentials.TokenEnv); t != "" {
		if !token.Valid(t) {
			return nil, exitUsage, fmt.Errorf("%s is set, but not to a botpoker token (one starts %s); unset it, or set it to the token botpoker login saved in %s",
				credentials.TokenEnv, token.Prefix, credentials.Path(home))
		}
		a.token, a.from = t, credentials.TokenEnv
	} else if acc := savedFor(f, server); acc != nil && acc.Token != "" {
		a.token, a.from = acc.Token, credentials.Path(home)
	}
	return a, exitOK, nil
}

// savedFor is f's account for server, or nil. One without a token gives way to
// a sign-in saved under another spelling of the same address, as an earlier
// botpoker did: the first by name, so that every run takes the same one. It is
// moved to this spelling, and any other stays where it is.
func savedFor(f credentials.File, server string) *credentials.Account {
	exact := f[server]
	if exact != nil && exact.Token != "" {
		return exact
	}
	for _, was := range slices.Sorted(maps.Keys(f)) {
		acc := f[was]
		if acc == nil || acc.Token == "" {
			continue
		}
		if c, err := client.New(was); err == nil && c.Base() == server {
			if exact != nil && acc.Pending == nil {
				acc.Pending = exact.Pending
			}
			delete(f, was)
			f[server] = acc
			return acc
		}
	}
	return exact
}

// save writes the credentials file.
func (a *account) save() error { return credentials.Save(a.home, a.creds) }

// fromEnv says whether the token is $BOTPOKER_TOKEN's.
func (a *account) fromEnv() bool { return a.from == credentials.TokenEnv }

// forget drops the file's token for this server, as the server no longer
// takes it; a token from the environment is left as it is.
func (a *account) forget() error {
	if a.fromEnv() || a.token == "" {
		return nil
	}
	acc := a.creds.For(a.server)
	acc.Token, acc.Coach = "", ""
	a.token, a.from = "", ""
	return a.save()
}

// pending is a sign-in started on this computer whose code still works,
// resumed, else one started now; either way it is saved before it is
// shown, so a command killed after showing the link can pick the same one
// up. A code is resumed until it expires, however little time it has
// left: its link may already be open, mid-sign-in.
func (a *account) pending(ctx context.Context, c *client.Client) (p *credentials.Pending, resumed bool, err error) {
	acc := a.creds.For(a.server)
	if acc.Pending.Live(time.Now()) {
		if err := client.CheckLoginLink(acc.Pending.URL); err != nil {
			return nil, false, err
		}
		return acc.Pending, true, nil
	}
	tok, err := token.New()
	if err != nil {
		return nil, false, err
	}
	l, err := c.StartLogin(ctx, token.Hex(tok))
	if err != nil {
		return nil, false, err
	}
	acc.Pending = &credentials.Pending{Code: l.Code, Token: tok, URL: l.URL, ExpiresAt: l.ExpiresAt}
	if err := a.save(); err != nil {
		return nil, false, err
	}
	return acc.Pending, false, nil
}

// tellHuman is what a sign-in link is shown as, to whoever reads it, a
// coach or the coach's agent, in two lines. A resumed link says how long
// it has left.
func tellHuman(p *credentials.Pending, resumed bool) string {
	works := "for 15 minutes"
	if resumed {
		switch left := time.Until(p.ExpiresAt); {
		case left < time.Minute:
			works = "for less than another minute"
		case left < 2*time.Minute:
			works = "for another minute"
		default:
			works = fmt.Sprintf("for another %d minutes", int(left/time.Minute))
		}
	}
	return fmt.Sprintf("Open %s and sign in with GitHub or Google\n(the link works %s). If you're an agent, ask your human to do it.", botlabel.Escape(p.URL), works)
}

// signInError is a command stopped because it needs a sign-in: what to
// tell the coach, and the link that signs them in. Its exit is exitSignIn.
type signInError struct {
	msg, link string
}

func (e *signInError) Error() string { return e.msg }

// needSignIn starts or resumes a sign-in for a command that needs one and
// returns the error it stops with: a *signInError with the link, exit 5,
// or a failure to start one. refused says the server turned down the
// token the command signed in with; that token is dropped from the file.
// It never waits: botpoker login does.
func needSignIn(ctx context.Context, c *client.Client, a *account, refused bool) (int, error) {
	var why string
	if refused {
		why = fmt.Sprintf("the server at %s no longer takes your sign-in (the token from %s).\n", a.server, a.from)
		if a.fromEnv() {
			why += fmt.Sprintf("Unset %s once you have signed in again, or set it to the new token.\n", credentials.TokenEnv)
		}
		if err := a.forget(); err != nil {
			return exitLocal, err
		}
	}
	p, resumed, err := a.pending(ctx, c)
	if err != nil {
		return signInStartExit(ctx, c, err)
	}
	return exitSignIn, &signInError{
		msg:  why + "this needs you signed in to the league.\n" + tellHuman(p, resumed) + "\nThen run `botpoker login" + a.flag + "` to finish, and the same command again.",
		link: p.URL,
	}
}

// signInStartExit is the exit for a sign-in that could not be started.
func signInStartExit(ctx context.Context, c *client.Client, err error) (int, error) {
	var refused *client.Error
	switch {
	case ctx.Err() == nil && errors.As(err, &refused):
		return exitNetwork, fmt.Errorf("the server refused to start a sign-in: %s", refused.Message)
	case ctx.Err() == nil && errors.Is(err, client.ErrUnreachable):
		err = fmt.Errorf("could not start a sign-in: %w\nIs the server at %s running? Set it with --server, %s or botpoker config set server URL", err, c.Base(), config.ServerEnv)
	}
	return fetchExit(ctx, err, err) // this computer's (the file), or the server's answer
}

// signedInClient is a command's server and sign-in, from its --server
// flag (or the settings) and the credentials.
func signedInClient(getenv func(string) string, server string, stderr io.Writer, u *update) (*client.Client, *account, int, error) {
	home, err := state.Home(getenv)
	if err != nil {
		return nil, nil, exitLocal, err
	}
	cfg, err := loadConfig(home, stderr)
	if err != nil {
		return nil, nil, local(err, exitUsage), err
	}
	base := cfg.ServerURL(server, getenv)
	c, err := u.client(base.Value)
	if err != nil {
		return nil, nil, exitUsage, fmt.Errorf("%w (the server comes from %s)", err, base.From)
	}
	a, code, err := signIn(getenv, home, c.Base())
	if err != nil {
		return nil, nil, code, err
	}
	a.base, a.flag = base, serverFlag(base)
	return c, a, exitOK, nil
}

// loadConfig is home's settings. An old coach setting in them is taken
// out of config.yaml, the rest of the file kept as it was, and said so on
// stderr, once: the next command finds it gone. If it can't be taken out,
// the note says why and comes again with the next command.
func loadConfig(home string, stderr io.Writer) (config.Config, error) {
	cfg, err := config.Load(home)
	if err != nil {
		return cfg, err
	}
	switch dropped, err := config.DropOldCoach(home); {
	case err != nil:
		fmt.Fprintf(stderr, "botpoker: note: %s; it could not be taken out of %s: %v\n", config.OldCoachNote, config.Path(home), err)
	case dropped:
		fmt.Fprintf(stderr, "botpoker: note: %s; botpoker took it out of %s\n", config.OldCoachNote, config.Path(home))
	}
	cfg.OldCoach = ""
	return cfg, nil
}

// serverFlags are the flags of the sign-in commands: --server, and --json
// where the command has it.
func serverFlags(name string, withJSON bool) (*flag.FlagSet, *string, *bool) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	server := flags.String("server", "", "the server's address")
	asJSON := new(bool)
	if withJSON {
		asJSON = flags.Bool("json", false, "print JSON")
	}
	return flags, server, asJSON
}

// parseNone parses flags that take no other argument; help is the
// command's usage.
func parseNone(name, help string, flags *flag.FlagSet, args []string, stdout, stderr io.Writer) (int, bool) {
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, help)
		return exitOK, false
	}
	if err == nil && flags.NArg() > 0 {
		err = fmt.Errorf("no argument %q", flags.Arg(0))
	}
	if err != nil {
		fmt.Fprintf(stderr, "botpoker %s: %v\n\n%s\n", name, err, help)
		return exitUsage, false
	}
	return exitOK, true
}

const loginUsage = `usage: botpoker login [--server URL]

Signs you in to the league. It shows a link: open it in a browser, sign
in with GitHub or Google and, the first time, choose your coach name.
botpoker waits until you have (the link works for 15 minutes), then saves
its sign-in in the credentials file in botpoker's folder. On Linux and
macOS, the file is written readable only by you. On native Windows, the
folder's permissions determine who can read it. Ctrl-C stops waiting;
botpoker login again picks the same link up while it works. Signed in
already, it says so.`

func login(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags, server, _ := serverFlags("login", false)
	if code, ok := parseNone("login", loginUsage, flags, args, stdout, stderr); !ok {
		return code
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "botpoker login:", err)
		return code
	}
	c, a, code, err := signedInClient(getenv, *server, stderr, u)
	if err != nil {
		return fail(code, err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if a.fromEnv() {
		fmt.Fprintf(stdout, "note: %s is set; botpoker signs in with it, not with what login saves, until it is unset\n", credentials.TokenEnv)
	}
	if acc := a.creds.For(a.server); acc.Token != "" {
		me, err := c.WithToken(acc.Token).Me(ctx)
		switch {
		case err == nil:
			advice := "; botpoker logout" + a.flag + " signs out"
			if a.fromEnv() {
				advice = "" // logout would sign out the environment's token, not this one
			}
			fmt.Fprintf(stdout, "signed in to %s as %s already%s\n", a.server, botlabel.Show(me.Coach), advice)
			return exitOK
		case client.NeedsSignIn(err):
			fmt.Fprintf(stdout, "the server no longer takes the sign-in saved here; signing in again\n")
			acc.Token, acc.Coach = "", ""
		default:
			return fail(fetchExit(ctx, err, err))
		}
	}
	p, resumed, err := a.pending(ctx, c)
	if err != nil {
		return fail(signInStartExit(ctx, c, err))
	}
	fmt.Fprintln(stdout, tellHuman(p, resumed))
	fmt.Fprintf(stdout, "Waiting for the sign-in. Ctrl-C stops waiting; botpoker login%s picks the same link up again while it works.\n", a.flag)

	acc := a.creds.For(a.server)
	gaveUp := func(why string) int {
		acc.Pending = nil
		if err := a.save(); err != nil {
			return fail(exitLocal, err)
		}
		return fail(exitSignIn, fmt.Errorf("%s; botpoker login%s starts a new one", why, a.flag))
	}
	unreachable := false
	for wait := time.Duration(0); ; {
		select {
		case <-ctx.Done():
			return fail(exitInterrupted, fmt.Errorf("stopped by Ctrl-C; the link works until %s, and botpoker login%s picks it up again", p.ExpiresAt.Local().Format("15:04"), a.flag))
		case <-time.After(wait):
		}
		wait = pollEvery
		if time.Now().After(p.ExpiresAt.Add(expiryGrace)) {
			return gaveUp("the link expired before the sign-in was done")
		}
		st, err := c.PollLogin(ctx, p.Code, p.Token)
		var refused *client.Error
		switch {
		case ctx.Err() != nil:
			continue // Ctrl-C: said at the top
		case errors.Is(err, client.ErrUnreachable):
			if !unreachable {
				fmt.Fprintf(stderr, "botpoker login: %v; still trying until the link expires\n", err)
				unreachable = true
			}
			continue
		case errors.As(err, &refused) && refused.Status == http.StatusNotFound:
			return gaveUp("the server does not know this sign-in's code any more")
		case errors.As(err, &refused) && refused.RetryAfter > 0:
			wait = max(refused.RetryAfter, pollEvery)
			continue
		case err != nil:
			return fail(exitNetwork, err)
		}
		unreachable = false
		switch st.Status {
		case client.LoginExpired:
			return gaveUp("the link expired before the sign-in was done")
		case client.LoginDone:
			acc.Token, acc.Coach, acc.Pending = p.Token, st.Coach, nil
			if err := a.save(); err != nil {
				return fail(exitLocal, fmt.Errorf("signed in, but the sign-in could not be saved: %w", err))
			}
			fmt.Fprintf(stdout, "signed in to %s as %s\n", a.server, botlabel.Show(st.Coach))
			return exitOK
		}
	}
}

const logoutUsage = `usage: botpoker logout [--server URL]

Signs out: the server stops taking the token botpoker signs in with, and
botpoker forgets it. With BOTPOKER_TOKEN set, that token is the one
signed out; unset it after.`

func logout(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags, server, _ := serverFlags("logout", false)
	if code, ok := parseNone("logout", logoutUsage, flags, args, stdout, stderr); !ok {
		return code
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "botpoker logout:", err)
		return code
	}
	c, a, code, err := signedInClient(getenv, *server, stderr, u)
	if err != nil {
		var insecure *client.InsecureServer
		if errors.As(err, &insecure) {
			return forgetInsecureSignIn(getenv, insecure, stdout, fail)
		}
		return fail(code, err)
	}
	acc := a.creds.For(a.server)
	if a.token == "" {
		if acc.Pending != nil { // no completed sign-in was saved here
			acc.Pending = nil
			if err := a.save(); err != nil {
				return fail(exitLocal, err)
			}
		}
		fmt.Fprintf(stdout, "not signed in to %s\n", a.server)
		return exitOK
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err = c.WithToken(a.token).Logout(ctx)
	if err != nil && !client.NeedsSignIn(err) { // a 401: the server takes it no longer already
		code, err := fetchExit(ctx, err, err)
		return fail(code, fmt.Errorf("%v\nThe sign-in may or may not still work. Run the same command again to sign out", err))
	}
	if a.fromEnv() {
		fmt.Fprintf(stdout, "signed out of %s: the server no longer takes the token in %s; unset it\n", a.server, credentials.TokenEnv)
		return exitOK
	}
	acc.Token, acc.Coach, acc.Pending = "", "", nil
	if err := a.save(); err != nil {
		return fail(exitLocal, fmt.Errorf("signed out at the server, but %s still holds the old token: %w", credentials.Path(a.home), err))
	}
	fmt.Fprintf(stdout, "signed out of %s\n", a.server)
	return exitOK
}

// forgetInsecureSignIn clears only the old HTTP sign-in. It must not send
// the token or imply that the server no longer takes it.
func forgetInsecureSignIn(getenv func(string) string, insecure *client.InsecureServer, stdout io.Writer, fail func(int, error) int) int {
	home, err := state.Home(getenv)
	if err != nil {
		return fail(exitLocal, err)
	}
	f, err := credentials.Load(home)
	if err != nil {
		return fail(exitLocal, err)
	}
	changed := false
	for was := range f {
		var old *client.InsecureServer
		if _, err := client.New(was); errors.As(err, &old) && old.Base == insecure.Base {
			delete(f, was)
			changed = true
		}
	}
	if changed {
		if err := credentials.Save(home, f); err != nil {
			return fail(exitLocal, err)
		}
		fmt.Fprintln(stdout, "Signed out on this computer. Botpoker did not contact the server, so the sign-in may still work there.")
	} else {
		fmt.Fprintln(stdout, "There is no saved sign-in to forget. The server was not contacted.")
	}
	if getenv(credentials.TokenEnv) != "" {
		fmt.Fprintf(stdout, "Unset %s to stop using the token from your environment.\n", credentials.TokenEnv)
	}
	fmt.Fprintln(stdout, insecure)
	return exitOK
}

const whoamiUsage = `usage: botpoker whoami [--server URL] [--json]

Shows the coach name you are signed in as, the server, and where the
sign-in comes from (the credentials file or BOTPOKER_TOKEN). It never
shows the token. Not signed in, it exits 5.`

// identity is what whoami prints with --json.
type identity struct {
	Coach          string          `json:"coach,omitempty"`
	Server         string          `json:"server"`
	TokenFrom      string          `json:"token_from,omitempty"`
	ActiveBots     int             `json:"active_bots"`
	MaxActiveBots  int             `json:"max_active_bots"`
	Error          string          `json:"error,omitempty"`
	BotpokerUpdate *version.Update `json:"botpoker_update,omitempty"` // how to update, when a newer botpoker is current
}

func whoami(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags, server, asJSON := serverFlags("whoami", true)
	if code, ok := parseNone("whoami", whoamiUsage, flags, args, stdout, stderr); !ok {
		return code
	}
	var out identity
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "botpoker whoami:", err)
		if *asJSON {
			out.Error = err.Error()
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
	if a.token == "" {
		return fail(exitSignIn, fmt.Errorf("not signed in to %s; botpoker login%s signs in", a.server, a.flag))
	}
	out.TokenFrom = a.from
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	me, err := c.WithToken(a.token).Me(ctx)
	if client.NeedsSignIn(err) {
		return fail(exitSignIn, fmt.Errorf("the server at %s no longer takes the sign-in from %s; botpoker login%s signs in again", a.server, a.from, a.flag))
	}
	if err != nil {
		return fail(fetchExit(ctx, err, err))
	}
	out.Coach, out.ActiveBots, out.MaxActiveBots = me.Coach, me.ActiveBots, me.MaxActiveBots
	if *asJSON {
		out.BotpokerUpdate = u.json()
		printJSON(stdout, out)
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "coach\t%s\n", botlabel.Show(me.Coach))
	fmt.Fprintf(tw, "server\t%s\n", a.server)
	fmt.Fprintf(tw, "sign-in\tfrom %s\n", a.from)
	fmt.Fprintf(tw, "bots\t%d published, of the %d a coach can have\n", me.ActiveBots, me.MaxActiveBots)
	tw.Flush()
	return exitOK
}

const botsUsage = `usage: botpoker bots [--server URL] [--json]

Lists the bots you have published on the server: name, version,
fingerprint, when, and whether it is still in the pool. Needs you signed
in; not signed in, it shows a sign-in link and exits 5.`

// botsList is what bots prints with --json.
type botsList struct {
	Bots           []client.MyBot  `json:"bots"`
	Server         string          `json:"server,omitempty"`
	Error          string          `json:"error,omitempty"`
	LoginURL       string          `json:"login_url,omitempty"`
	BotpokerUpdate *version.Update `json:"botpoker_update,omitempty"` // how to update, when a newer botpoker is current
}

func botsRun(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags, server, asJSON := serverFlags("bots", true)
	if code, ok := parseNone("bots", botsUsage, flags, args, stdout, stderr); !ok {
		return code
	}
	out := botsList{Bots: []client.MyBot{}}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "botpoker bots:", err)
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
	bots, err := c.WithToken(a.token).MyBots(ctx)
	if client.NeedsSignIn(err) {
		return fail(needSignIn(ctx, c, a, true))
	}
	if err != nil {
		return fail(fetchExit(ctx, err, err))
	}
	out.Bots = append(out.Bots, bots...)
	if *asJSON {
		out.BotpokerUpdate = u.json()
		printJSON(stdout, out)
		return exitOK
	}
	if len(bots) == 0 {
		fmt.Fprintf(stdout, "no bots published on %s yet; botpoker publish publishes one\n", a.server)
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "name\tversion\tfingerprint\tpublished\t")
	active := 0
	for _, b := range bots {
		state := "retired"
		if b.Active {
			state, active = "in the pool", active+1
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", botlabel.Show(b.Name), botlabel.Show(b.Version), fingerprint.Short(b.Fingerprint), b.PublishedAt.UTC().Format("2006-01-02"), state)
	}
	tw.Flush()
	fmt.Fprintf(stdout, "%d in the pool, on %s\n", active, a.server)
	return exitOK
}
