package session

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/open-bot-poker-league/botpoker/engine"
)

// The cards are ChaCha8's, keyed with the deck stream's whole digest, not
// the PCG every other stream uses.
func TestTheDeckIsChaCha8(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]uint64{{5, 17}, {0, 1}, {1 << 63, 99999}} {
		p := rand.New(rand.NewChaCha8(digest(c[0], "deck", c[1]))).Perm(52)
		d := Deck(c[0], int(c[1]), 6)
		for i := range d {
			if int(d[i]) != p[i] {
				t.Fatalf("Deck(%d, %d) card %d: %v, ChaCha8 deals %v", c[0], c[1], i, d[i], engine.Card(p[i]))
			}
		}
		if q := stream(c[0], "deck", c[1]).Perm(52); slices.Equal(q[:len(d)], p[:len(d)]) {
			t.Fatalf("Deck(%d, %d): PCG deals the same cards", c[0], c[1])
		}
	}
}

// BenchmarkDeck is one hand's cards: the deck stream made and shuffled.
func BenchmarkDeck(b *testing.B) {
	for i := 0; b.Loop(); i++ {
		Deck(7, i, 6)
	}
}

func cards[C fmt.Stringer](cs []C) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.String()
	}
	return out
}
