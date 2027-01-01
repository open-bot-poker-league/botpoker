// Package pooldraw draws the bots that sit at a table beside a challenger
// from the league's pool. obpl-server draws a league session's defenders
// with it, and botpoker draws a table's (botpoker table) with it: one rule
// in one place. The rule: never a bot left out (the challenger itself, and
// its coach's other bots), at most one bot per coach, OBPL Team excepted,
// in an order fixed by a seed.
package pooldraw

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
)

// Bot is a pool bot as the draw sees it.
type Bot struct {
	Fingerprint   string
	Name, Version string
	// Coach is its coach's name, as errors show it.
	Coach string
	// Owner is whose bot it is: two bots of one Owner never sit at one
	// table, unless they are Team's.
	Owner string
	// Team: the bot is the OBPL Team's, which may seat more than one.
	Team bool
}

// Skip is a bot the draw passed over, and why.
type Skip struct {
	Bot
	Reason string
}

// Leave is what a table never draws for challenger: the bot itself and,
// unless it is the Team's, every other bot of its owner.
func Leave(pool []Bot, challenger Bot) map[string]bool {
	leave := map[string]bool{challenger.Fingerprint: true}
	if !challenger.Team {
		for _, b := range pool {
			if b.Owner == challenger.Owner {
				leave[b.Fingerprint] = true
			}
		}
	}
	return leave
}

// Pick draws bots from pool at random, never one whose fingerprint is in
// leave and at most one per owner (the Team's excepted), and offers each to
// seat until n are seated. seat says why a bot can't be seated ("" when it
// was), or stops the draw with an error. The draw is by seed: the same
// pool and seed offer the same bots in the same order, whatever order the
// pool is listed in. It gives back the bots seated, in the order drawn,
// and the bots passed over; an error when the owner rule or seat's
// refusals leave too few, or ctx's error once ctx is done: no bot is
// offered after that, and a draw cut short is not taken for a pool too
// small. table is what the errors call the table ("a league table").
func Pick(ctx context.Context, pool []Bot, leave map[string]bool, n int, seed uint64, table string, seat func(Bot) (string, error)) (seated []Bot, skipped []Skip, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	var others []Bot
	available := map[string]bool{}
	team := 0
	for _, b := range pool {
		if leave[b.Fingerprint] {
			continue
		}
		others = append(others, b)
		if b.Team {
			team++
		} else {
			available[b.Owner] = true
		}
	}
	if slots := len(available) + team; slots < n {
		return nil, nil, fmt.Errorf("%s needs %d defenders; the pool can supply only %d with one bot per coach (except %s). Nothing was played or uploaded", table, n, slots, limits.TeamCoach)
	}
	sort.Slice(others, func(i, j int) bool { return others[i].Fingerprint < others[j].Fingerprint })
	r := rand.New(rand.NewPCG(seed, 0x6c6561677565)) // "league"
	r.Shuffle(len(others), func(i, j int) { others[i], others[j] = others[j], others[i] })
	owners := map[string]bool{}
	for _, b := range others {
		if len(seated) == n {
			break
		}
		if err := ctx.Err(); err != nil {
			return seated, skipped, err
		}
		if owners[b.Owner] {
			continue
		}
		why, err := seat(b)
		if err != nil {
			return seated, skipped, err
		}
		if why != "" {
			skipped = append(skipped, Skip{b, why})
			continue
		}
		if !b.Team {
			owners[b.Owner] = true
		}
		seated = append(seated, b)
	}
	if err := ctx.Err(); err != nil {
		return seated, skipped, err
	}
	if len(seated) < n {
		names := make([]string, len(skipped))
		for i, s := range skipped {
			names[i] = fmt.Sprintf("%s %s by %s (%s)", botlabel.Quote(s.Name), botlabel.Show(s.Version), botlabel.Show(s.Coach), fingerprint.Short(s.Fingerprint))
		}
		return seated, skipped, fmt.Errorf("%s needs %d defenders; only %d could be seated with one bot per coach (except %s). %d bots would not load here: %s. Nothing was played or uploaded",
			table, n, len(seated), limits.TeamCoach, len(skipped), strings.Join(names, ", "))
	}
	return seated, skipped, nil
}
