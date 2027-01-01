// Command botpoker is the Open Bot Poker League's one CLI: one-shot
// subcommands, no prompts, for a coach or the coach's coding agent.
//
// botpoker alone prints its usage and where the SDK docs are.
package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/bothelper"
	"github.com/open-bot-poker-league/botpoker/internal/compilechild"
	"github.com/open-bot-poker-league/botpoker/internal/session"
)

// DocsURL is the SDK docs on the web; DocsPath is the same docs in the SDK.
const (
	DocsURL  = "https://openbotpokerleague.org/docs/SDK.md"
	DocsPath = "docs/SDK.md"
)

// Exit codes, the same for every subcommand.
const (
	exitOK      = 0
	exitBot     = 1 // the bot failed: a crash, a bad action, over its limits
	exitUsage   = 2
	exitNetwork = 3 // the server could not be reached, or refused
	exitLocal   = 4 // this computer failed: a disk, permissions, the history
	exitSignIn  = 5 // sign in first: the command needs you signed in to the league
	// exitInterrupted is a run stopped by Ctrl-C (the shell's 128 + SIGINT);
	// what it played is written, its results saying so.
	exitInterrupted = 130
)

// A command is one subcommand: botpoker <name> <args>. run gets the
// arguments after the name and returns the exit code.
type command struct {
	name    string
	args    string // its arguments, for the usage line
	summary string // one line
	run     func(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int
}

// commands are botpoker's subcommands, in the order the usage lists them.
// A subcommand is its own file and one entry here.
var commands = []command{starterCmd, tableCmd, loginCmd, publishCmd, leagueCmd, statusCmd, resumeCmd, abandonCmd, standingsCmd, botsCmd, retireCmd, whoamiCmd, logoutCmd, reportCmd, feedbackCmd, configCmd, versionCmd}

func main() {
	compileInChildren()
	os.Exit(run(os.Getenv, os.Args[1:], os.Stdout, os.Stderr))
}

// renamed are old names of commands that still run: each says its new
// name on stderr, then runs as that command, so its stdout is the same.
// The usage lists only the new names.
var renamed = map[string]string{"beginner": "starter"}

// compileInChildren makes botpoker compile every bot it loads (the
// coach's, a Starter Bot, a pool bot) in a process of its own, within
// the limits on a compile (package compilechild); and, when botpoker is
// that process, compiles the bot and exits. main calls it first, as do
// the tests.
func compileInChildren() {
	compilechild.Serve()
	bothelper.Serve()
	session.CompileWith(compilechild.Compile)
}

// run is botpoker with args. It reads its environment only through
// getenv, so a test can give each run its own.
func run(getenv func(string) string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stdout)
		return exitOK
	}
	if args[0] == "help" || isHelp(args[0]) {
		usage(stdout)
		return exitOK
	}
	name := args[0]
	if to, ok := renamed[name]; ok {
		fmt.Fprintf(stderr, "botpoker: %s is now %s: botpoker %s\n", name, to, to)
		name = to
	}
	for _, c := range commands {
		if c.name == name {
			u := &update{}
			code := c.run(getenv, args[1:], stdout, stderr, u)
			u.tell(stderr)
			return code
		}
	}
	if args[0] == "share" {
		fmt.Fprintln(stderr, "botpoker: share was renamed to publish: botpoker publish mybot.wasm --name N --version V [--data dir]")
		return exitUsage
	}
	fmt.Fprintf(stderr, "botpoker: no command %q\n\n", args[0])
	usage(stderr)
	return exitUsage
}

// isHelp says whether arg asks for help.
func isHelp(arg string) bool { return arg == "-h" || arg == "-help" || arg == "--help" }

func usage(w io.Writer) {
	var b strings.Builder
	b.WriteString("botpoker: build a poker bot, play it against the Open Bot Poker League's\nStarter Bots and coaches' published bots, on your computer.\n\n")
	b.WriteString("Usage: botpoker <command> [arguments]\n\n")
	if len(commands) > 0 {
		b.WriteString("Commands:\n")
		for _, c := range commands {
			fmt.Fprintf(&b, "  botpoker %s %s\n      %s\n", c.name, c.args, c.summary)
		}
		b.WriteString("\nRun botpoker <command> -h for a command's flags.\n\n")
	}
	fmt.Fprintf(&b, "Docs: %s\n  (in the SDK: %s)\n", DocsURL, DocsPath)
	io.WriteString(w, b.String())
}
