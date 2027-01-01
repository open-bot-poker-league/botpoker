package pooldraw

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func all(Bot) (string, error) { return "", nil }

// The owner, not the coach's name, is what one bot per coach counts; the
// Team's bots may sit together.
func TestOnePerOwnerTeamExcepted(t *testing.T) {
	var pool []Bot
	for i := range 4 {
		pool = append(pool, Bot{Fingerprint: fmt.Sprintf("%064x", i+1), Coach: "Same Name", Owner: fmt.Sprintf("acct%d", i)})
	}
	for i := range 3 {
		pool = append(pool, Bot{Fingerprint: fmt.Sprintf("%064x", 100+i), Coach: "OBPL Team", Owner: "team", Team: true})
	}
	pool = append(pool, Bot{Fingerprint: fmt.Sprintf("%064x", 200), Coach: "Twin", Owner: "acct0"})
	for seed := range uint64(200) {
		seated, _, err := Pick(context.Background(), pool, map[string]bool{}, 5, seed, "a table", all)
		if err != nil {
			t.Fatal(err)
		}
		owners := map[string]int{}
		for _, b := range seated {
			owners[b.Owner]++
		}
		for o, k := range owners {
			if k > 1 && o != "team" {
				t.Fatalf("seed %d: owner %s seated %d times: %v", seed, o, k, seated)
			}
		}
		if len(seated) != 5 {
			t.Fatalf("seed %d: %d seated", seed, len(seated))
		}
	}
}

// Leave leaves out the challenger and its owner's other bots, but only
// the challenger itself when it is the Team's.
func TestLeave(t *testing.T) {
	pool := []Bot{{Fingerprint: "a", Owner: "x"}, {Fingerprint: "b", Owner: "x"}, {Fingerprint: "c", Owner: "y"},
		{Fingerprint: "t1", Owner: "team", Team: true}, {Fingerprint: "t2", Owner: "team", Team: true}}
	if got := Leave(pool, pool[0]); len(got) != 2 || !got["a"] || !got["b"] {
		t.Errorf("Leave(a) = %v", got)
	}
	if got := Leave(pool, pool[3]); len(got) != 1 || !got["t1"] {
		t.Errorf("Leave(t1) = %v", got)
	}
}

// The same pool in any order, with the same seed, seats the same bots in
// the same order.
func TestSeedFixesTheDraw(t *testing.T) {
	var pool []Bot
	for i := range 12 {
		pool = append(pool, Bot{Fingerprint: fmt.Sprintf("%064x", i*7+3), Owner: fmt.Sprintf("o%d", i)})
	}
	rev := append([]Bot(nil), pool...)
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	a, _, _ := Pick(context.Background(), pool, nil, 5, 42, "a table", all)
	b, _, _ := Pick(context.Background(), rev, nil, 5, 42, "a table", all)
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Errorf("listing order changed the draw:\n%v\n%v", a, b)
	}
}

func TestTooFewOwners(t *testing.T) {
	pool := []Bot{{Fingerprint: "a", Owner: "x"}, {Fingerprint: "b", Owner: "x"}, {Fingerprint: "c", Owner: "y"}}
	_, _, err := Pick(context.Background(), pool, nil, 5, 1, "a league table", all)
	if err == nil || !strings.Contains(err.Error(), "a league table needs 5 defenders; the pool can supply only 2") {
		t.Fatalf("err = %v", err)
	}
}

// When too few load, the error names each skipped bot as other coaches'
// text is printed: a name from before names were checked, over the
// 40-character limit and holding a terminal escape, is escaped and cut.
func TestTooFewLoadNamesThemCut(t *testing.T) {
	long := "\x1b[2J" + strings.Repeat("n", 60)
	var pool []Bot
	for i := range 6 {
		pool = append(pool, Bot{Fingerprint: fmt.Sprintf("%064x", i), Name: long, Version: "1", Coach: fmt.Sprint("c", i), Owner: fmt.Sprint("c", i)})
	}
	_, skipped, err := Pick(context.Background(), pool, nil, 5, 1, "a league table", func(Bot) (string, error) { return "no", nil })
	if err == nil || len(skipped) != 6 {
		t.Fatalf("err = %v, %d skipped", err, len(skipped))
	}
	want := `"\x1b[2J` + strings.Repeat("n", 40-4) + `…" 1 by c` // ESC [ 2 J are 4 of the 40
	if !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), strings.Repeat("n", 40)) || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("err = %v\nwant it to name the bot as %s", err, want)
	}
}
