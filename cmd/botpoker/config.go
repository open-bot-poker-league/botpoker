package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

var configCmd = command{"config", "[--server URL | set <key> <value>]", "show the settings, or set one (server)", configRun}

func configRun(getenv func(string) string, args []string, stdout, stderr io.Writer, _ *update) int {
	flags := flag.NewFlagSet("config", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.String("server", "", "accepted for display, ignored")
	args, err := parseSome(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, configUsage)
		return exitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "botpoker config: %v\n\n%s\n", err, configUsage)
		return exitUsage
	}
	if len(args) > 0 && flags.NFlag() > 0 {
		fmt.Fprintln(stderr, "botpoker config: --server is only accepted when showing settings; omit it to set a value")
		return exitUsage
	}
	home, err := state.Home(getenv)
	if err != nil {
		fmt.Fprintln(stderr, "botpoker config:", err)
		return exitUsage
	}
	c, err := loadConfig(home, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "botpoker config:", err)
		return exitUsage
	}
	switch {
	case len(args) == 0:
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		for _, v := range c.Values(getenv) {
			if v.From == "" {
				fmt.Fprintf(tw, "%s\t(not set)\n", v.Key)
				continue
			}
			fmt.Fprintf(tw, "%s\t%s\t(%s)\n", v.Key, v.Value, v.From)
		}
		tw.Flush()
		fmt.Fprintf(stdout, "file: %s\n", config.Path(home))
		return exitOK
	case len(args) == 3 && args[0] == "set":
		if err := c.Set(args[1], args[2]); err != nil {
			fmt.Fprintln(stderr, "botpoker config set:", err)
			return exitUsage
		}
		if err := config.Save(home, c); err != nil {
			fmt.Fprintln(stderr, "botpoker config set:", err)
			return exitUsage
		}
		fmt.Fprintf(stdout, "saved %s %q to %s\n", args[1], args[2], config.Path(home))
		return exitOK
	}
	fmt.Fprintln(stderr, configUsage)
	return exitUsage
}

const configUsage = `usage: botpoker config [--server URL | set <key> <value>]

Shows each setting, its value and where it came from, or sets one
in config.yaml. Settings: server. When showing settings, --server is
accepted but ignored. Omit it when setting a value. The environment
(BOTPOKER_SERVER) wins over config.yaml. Your coach name comes from
your league account: botpoker whoami shows it.`
