// Package fishpool finds the Starter Bots ("fish") a trainer plays
// against and loads them as the league does: each from its published
// module and data, in the engine's sandbox.
//
// The fish come from one of two places: the server's pool, fetched into
// botpoker's folder as botpoker starter fetches them (FromServer), or a
// folder built from this SDK by go run ./starterbots/build (FromDir).
package fishpool

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// Fish is one Starter Bot's files on this computer.
type Fish struct {
	Name        string
	Version     string // empty for a fish from FromDir
	Fingerprint string // empty for a fish from FromDir
	Wasm        string // its module
	Data        string // its data folder, empty when it has none
}

// FromServer is the server's Starter Bots named in names (nil: all of
// them), in that order, each fetched into botpoker's folder unless a copy
// there still has its fingerprint; a fish not named is not downloaded.
// server is the server's URL, empty for botpoker's own (its config, then
// BOTPOKER_SERVER); getenv is os.Getenv or a stand-in.
func FromServer(ctx context.Context, server string, names []string, getenv func(string) string) ([]Fish, error) {
	home, err := state.Home(getenv)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(home)
	if err != nil {
		return nil, err
	}
	c, err := client.New(cfg.ServerURL(server, getenv).Value)
	if err != nil {
		return nil, err
	}
	pool, err := c.Pool(ctx)
	if err != nil {
		return nil, err
	}
	var listed []Fish
	entries := map[string]client.Entry{}
	for _, e := range pool {
		if e.Beginner {
			listed = append(listed, Fish{Name: e.Name, Version: e.Version, Fingerprint: e.Fingerprint})
			entries[e.Fingerprint] = e
		}
	}
	if len(listed) == 0 {
		return nil, fmt.Errorf("the server at %s lists no Starter Bots", c.Base())
	}
	sort.Slice(listed, func(i, j int) bool { return listed[i].Name < listed[j].Name })
	want := listed
	if names != nil {
		if want, err = Pick(listed, names); err != nil {
			return nil, fmt.Errorf("the server at %s: %w", c.Base(), err)
		}
	}
	st, err := state.Open(home)
	if err != nil {
		return nil, err
	}
	// A download is installed whole. Like the trainer itself, we can
	// read a complete set without excluding a game in the same home.
	dirs := make([]string, len(want))
	complete := true
	for i, f := range want {
		dir, err := st.BotDir(f.Fingerprint)
		if err != nil {
			return nil, err
		}
		dirs[i] = dir
		if complete {
			var bot client.Bot
			bot, complete = client.Cached(entries[f.Fingerprint], dir)
			want[i].Wasm, want[i].Data = bot.Wasm, bot.Data
		}
	}
	if complete {
		return want, nil
	}
	// Fetch rechecks every bot under the lock, including earlier hits.
	unlock, err := state.LockRun(home, false)
	if err != nil {
		return nil, err
	}
	defer unlock()
	for i, f := range want {
		bot, err := c.Fetch(ctx, entries[f.Fingerprint], dirs[i])
		if err != nil {
			return nil, fmt.Errorf("fetching %s from %s: %w", botlabel.Show(f.Name), c.Base(), err)
		}
		want[i].Wasm, want[i].Data = bot.Wasm, bot.Data
	}
	return want, nil
}

// FromDir is the fish in dir as starterbots/build lays them out:
// dir/<bot>/<bot>.wasm, with its data in dir/<bot>/data/ if that exists.
// A folder without its module is skipped.
func FromDir(dir string) ([]Fish, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Fish
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		wasm := filepath.Join(dir, e.Name(), e.Name()+".wasm")
		if _, err := os.Stat(wasm); err != nil {
			continue
		}
		f := Fish{Name: e.Name(), Wasm: wasm}
		if st, err := os.Stat(filepath.Join(dir, e.Name(), "data")); err == nil && st.IsDir() {
			f.Data = filepath.Join(dir, e.Name(), "data")
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s holds no built Starter Bots (<bot>/<bot>.wasm): run go run ./starterbots/build", dir)
	}
	return out, nil
}

// Pick is the fish named in names, in that order, matched without regard
// to case. The error names every one missing and what there is.
func Pick(all []Fish, names []string) ([]Fish, error) {
	var out []Fish
	var missing []string
	for _, n := range names {
		found := false
		for _, f := range all {
			if strings.EqualFold(f.Name, n) {
				out, found = append(out, f), true
				break
			}
		}
		if !found {
			missing = append(missing, botlabel.Show(n))
		}
	}
	if len(missing) > 0 {
		have := make([]string, len(all))
		for i, f := range all {
			have[i] = botlabel.Show(f.Name)
		}
		return nil, fmt.Errorf("no Starter Bot named %s (there are %s)", strings.Join(missing, ", "), strings.Join(have, ", "))
	}
	return out, nil
}

// Find is the fish named in names, in that order: from dir, a folder
// built by starterbots/build (FromDir), or when dir is empty from the
// server's pool (FromServer, which downloads only those named).
func Find(ctx context.Context, names []string, dir, server string, getenv func(string) string) ([]Fish, error) {
	if dir == "" {
		return FromServer(ctx, server, names, getenv)
	}
	all, err := FromDir(dir)
	if err != nil {
		return nil, err
	}
	return Pick(all, names)
}

// Program is a fish compiled once, to seat as many copies as wanted.
type Program struct {
	Fish
	prog *arena.Program
	data fs.FS
}

// Compile compiles f's module.
func Compile(ctx context.Context, f Fish) (*Program, error) {
	wasm, err := os.ReadFile(f.Wasm)
	if err != nil {
		return nil, err
	}
	p, err := session.Compile(ctx, wasm)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", botlabel.Show(f.Name), err)
	}
	var data fs.FS
	if f.Data != "" {
		data = os.DirFS(f.Data)
	}
	return &Program{Fish: f, prog: p, data: data}, nil
}

// ErrLoad is a fish that did not load (its fault is in the error).
var ErrLoad = errors.New("did not load")

// Seat loads a copy of the fish with its data in a seat of its own, as at
// a league table. Close it when done.
func (p *Program) Seat() (*arena.Bot, error) {
	b, err := session.Seat(p.prog, p.data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", botlabel.Show(p.Name), err)
	}
	if f := b.Report().Fault; f != nil {
		b.Close()
		return nil, fmt.Errorf("%s %w: %v", botlabel.Show(p.Name), ErrLoad, f)
	}
	return b, nil
}
