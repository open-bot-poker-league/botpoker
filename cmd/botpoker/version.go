package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/version"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

var versionCmd = command{"version", "[--json] [--server URL]", "print botpoker's version, and the Go and system it was built for", versionRun}

const versionUsage = `usage: botpoker version [--json] [--server URL]

Prints botpoker's version, the Go version it was built with, and the
system it was built for. It asks no server; --server is accepted but ignored.
Commands that ask one say
when a newer botpoker is current (see Updating in docs/SDK.md).`

// versionRun prints botpoker's version.
func versionRun(_ func(string) string, args []string, stdout, stderr io.Writer, _ *update) int {
	flags := flag.NewFlagSet("version", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.String("server", "", "accepted but ignored")
	asJSON := flags.Bool("json", false, "print one JSON object")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, versionUsage)
		return exitOK
	} else if err != nil || flags.NArg() > 0 {
		if err == nil {
			err = fmt.Errorf("version takes no arguments, got %q", flags.Arg(0))
		}
		fmt.Fprintf(stderr, "botpoker version: %v\n\n%s\n", err, versionUsage)
		return exitUsage
	}
	if *asJSON {
		printJSON(stdout, map[string]string{"version": sdk.Version, "go": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH})
		return exitOK
	}
	fmt.Fprintf(stdout, "botpoker %s (%s, %s/%s)\n", sdk.Version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	return exitOK
}

// update is what one run of botpoker learns of the botpoker versions the
// server names: every client the command makes records them (client). At
// the end, run says on stderr if this botpoker is behind the server's
// current one, unless the command put that in its --json object (json).
type update struct {
	versions client.Versions
	inJSON   bool
}

// client is a client of the server at base that records the versions
// the server names.
func (u *update) client(base string) (*client.Client, error) {
	c, err := client.New(base)
	if err == nil {
		c.Tell(&u.versions)
	}
	return c, err
}

// json is the botpoker_update field of a --json object: how to update, or
// nil when this botpoker is current. Once a command has asked for it, the
// stderr line is left out.
func (u *update) json() *version.Update {
	u.inJSON = true
	if up, ok := u.versions.Behind(); ok {
		return &up
	}
	return nil
}

// tell writes the one line saying botpoker is behind, if it is and the
// command's --json object didn't say so.
func (u *update) tell(w io.Writer) {
	if u.inJSON {
		return
	}
	if up, ok := u.versions.Behind(); ok {
		fmt.Fprintf(w, "botpoker %s is out of date; %s is current. To update, %s.\n", up.Version, up.Current, up.Steps)
	}
}
