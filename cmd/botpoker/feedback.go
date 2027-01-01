package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/token"
	"github.com/open-bot-poker-league/botpoker/internal/version"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

var feedbackCmd = command{"feedback", `"text" [--run <run>]`, "send a message to the league's operators", feedback}

const feedbackUsage = `usage: botpoker feedback "text" [--run <run>] [--server URL] [--json]

Sends text, at most 4 KiB, to the server's operators, with botpoker's
version, this computer's system (as linux/amd64) and, when you are
signed in, your coach name if available (botpoker whoami); it needs no
sign-in.
--run <run> attaches that run's scores (the "scores" of its
results.json, as botpoker report shows them; never its hands or its
database): <run> is as botpoker report takes it. It
prints exactly what it sends, then the id the server filed it under.

Exit codes: 0 sent; 2 usage (no text, text too long, no such run);
3 the server refused it or could not be reached; 4 a file on this
computer could not be read.`

// sentFeedback is what feedback prints with --json.
type sentFeedback struct {
	Server         string          `json:"server,omitempty"`
	Sent           json.RawMessage `json:"sent,omitempty"` // the message, exactly as sent
	ID             string          `json:"id,omitempty"`
	Error          string          `json:"error,omitempty"`
	BotpokerUpdate *version.Update `json:"botpoker_update,omitempty"` // how to update, when a newer botpoker is current
}

func feedback(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags := flag.NewFlagSet("feedback", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	run := flags.String("run", "", "a run whose scores to attach")
	server := flags.String("server", "", "the server's address")
	asJSON := flags.Bool("json", false, "print one JSON object instead of a log")
	text, err := parseOne(flags, args, "the text to send, in quotes", "text")
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, feedbackUsage)
		return exitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "botpoker feedback: %v\n\n%s\n", err, feedbackUsage)
		return exitUsage
	}

	log, out := stdout, sentFeedback{}
	if *asJSON {
		log = stderr
	}
	finish := func(code int, err error) int {
		if err != nil {
			out.Error = err.Error()
			fmt.Fprintln(stderr, "botpoker feedback:", err)
		}
		if *asJSON {
			out.BotpokerUpdate = u.json()
			printJSON(stdout, out)
		}
		return code
	}

	switch {
	case strings.TrimSpace(text) == "":
		return finish(exitUsage, errors.New("the text is empty"))
	case len(text) > limits.FeedbackTextBytes:
		return finish(exitUsage, fmt.Errorf("the text is %d bytes, over the limit of %d", len(text), limits.FeedbackTextBytes))
	}
	home, err := state.Home(getenv)
	if err != nil {
		return finish(exitLocal, err)
	}
	cfg, err := loadConfig(home, stderr)
	if err != nil {
		return finish(local(err, exitUsage), err)
	}
	base := cfg.ServerURL(*server, getenv)
	c, err := u.client(base.Value)
	if err != nil {
		return finish(exitUsage, fmt.Errorf("%v (the server comes from %s)", err, base.From))
	}
	out.Server = c.Base()
	f := client.Feedback{Text: text, SDKVersion: sdk.Version, OS: runtime.GOOS, Arch: runtime.GOARCH}
	if *run != "" {
		if f.Run, err = runScores(getenv, *run); errors.Is(err, fs.ErrNotExist) {
			return finish(exitUsage, fmt.Errorf("no run %s: %w", *run, err))
		} else if err != nil {
			return finish(exitLocal, err)
		}
	}
	ctx := context.Background()
	tok, coach := feedbackIdentity(ctx, getenv, home, c)
	if tok != "" {
		// The header, not the optional coach field, links the account.
		c = c.WithToken(tok)
	}
	f.Coach = coach
	body, err := client.FeedbackBody(f)
	if err == nil && len(body) > limits.FeedbackBytes && f.Coach != "" {
		// Keep the token for attribution, but don't let the optional label
		// prevent feedback that would fit without it.
		f.Coach = ""
		body, err = client.FeedbackBody(f)
	}
	if err != nil {
		return finish(exitLocal, err)
	}
	if len(body) > limits.FeedbackBytes {
		return finish(exitUsage, fmt.Errorf("the message is %d bytes, over the limit of %d: shorten the text", len(body), limits.FeedbackBytes))
	}
	out.Sent = body
	fmt.Fprintf(log, "sending to %s:\n%s\n", c.Base(), body)
	id, err := c.PostFeedback(ctx, body)
	if err != nil {
		return finish(exitNetwork, err)
	}
	out.ID = id
	fmt.Fprintf(log, "sent; the server filed it as %s\n", botlabel.Escape(id))
	return finish(exitOK, nil)
}

// runScores is the scores of run, as its results.json has them: nothing
// else of the run.
func runScores(getenv func(string) string, run string) (*scores.Scores, error) {
	dir, err := runDir(getenv, run)
	if err != nil {
		return nil, err
	}
	r, err := report.Read(filepath.Join(dir, "results.json"))
	if err != nil {
		return nil, err
	}
	return &r.Scores, nil
}

// feedbackIdentity uses the normal sign-in lookup, but feedback never
// requires a sign-in or starts one. The environment token has no cached
// name: ask the selected server briefly, without making that GET a
// prerequisite for the POST.
func feedbackIdentity(ctx context.Context, getenv func(string) string, home string, c *client.Client) (tok, coach string) {
	a, _, err := signIn(getenv, home, c.Base())
	if err != nil || !token.Valid(a.token) {
		return "", ""
	}
	if a.fromEnv() {
		lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		me, err := c.WithToken(a.token).Me(lookup)
		if client.NeedsSignIn(err) {
			return "", ""
		}
		if err == nil {
			coach = me.Coach
		}
	} else {
		coach = a.creds[c.Base()].Coach
	}
	// An unusable optional field must not stop the feedback from filing.
	if len(coach) > limits.FeedbackFieldBytes || strings.ContainsFunc(coach, unicode.IsControl) {
		coach = ""
	}
	return a.token, coach
}
