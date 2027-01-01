package main

import (
	"context"
	"fmt"
	"io"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/starterbots/internal/fishpool"
)

// DefaultOpponents are the Starter Bots training plays against. Archerfish
// is left out because its search makes it far slower than the rest, and
// Perch because the league may not mark it as an opponent.
const DefaultOpponents = "Bass,Stickleback,Sturgeon,Piranha"

// findOpponents is the fish named in names (fishpool.Find), each named on log.
func findOpponents(ctx context.Context, names []string, dir, server string, log io.Writer, getenv func(string) string) ([]fishpool.Fish, error) {
	fish, err := fishpool.Find(ctx, names, dir, server, getenv)
	if err != nil {
		return nil, err
	}
	for _, f := range fish {
		id := "built"
		if f.Fingerprint != "" {
			id = botlabel.Show(f.Version) + " (" + fingerprint.Short(f.Fingerprint) + ")"
		}
		fmt.Fprintf(log, "selfplay: opponent %s %s  %s\n", botlabel.Show(f.Name), id, f.Wasm)
	}
	return fish, nil
}

// seated is the opponents every worker plays: each fish compiled once and
// seated once per worker, each copy in the engine's sandbox with its own
// memory, as at a real table.
type seated struct {
	progs []*fishpool.Program
	bots  [][]*arena.Bot // bots[w][i]: worker w's copy of opponent i
}

func seatOpponents(ctx context.Context, fish []fishpool.Fish, workers int) (*seated, error) {
	s := &seated{bots: make([][]*arena.Bot, workers)}
	for _, f := range fish {
		p, err := fishpool.Compile(ctx, f)
		if err != nil {
			return nil, err
		}
		s.progs = append(s.progs, p)
	}
	for w := range workers {
		for _, p := range s.progs {
			b, err := p.Seat()
			if err != nil {
				s.close()
				return nil, err
			}
			s.bots[w] = append(s.bots[w], b)
		}
	}
	return s, nil
}

// reseat replaces every copy that faulted in the last round (a fault
// stands a bot up for good) with a fresh one in its place, which the
// worker plays from its next hand, and says so on log.
func (s *seated) reseat(log io.Writer) error {
	for w := range s.bots {
		for i, b := range s.bots[w] {
			f := b.Report().Fault
			if f == nil {
				continue
			}
			fmt.Fprintf(log, "selfplay: %s faulted (%v); seated again\n", botlabel.Show(s.progs[i].Name), f)
			b.Close()
			nb, err := s.progs[i].Seat()
			if err != nil {
				return err
			}
			s.bots[w][i] = nb
		}
	}
	return nil
}

func (s *seated) close() {
	for _, ws := range s.bots {
		for _, b := range ws {
			b.Close()
		}
	}
}
