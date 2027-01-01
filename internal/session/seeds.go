package session

import (
	"crypto/sha256"
	"encoding/binary"
	"math/rand/v2"
)

// Every random stream a table uses comes from one rule: a stream is
// named by a seed, a label and a number, and its generator is seeded with
// SHA-256 over the three. A hand's cards (deckStream) come from ChaCha8
// keyed with all 32 bytes: a cryptographic generator, so the cards a seat
// sees give away nothing of the ones it does not. Every other stream is
// PCG seeded with the first 16 bytes. PCG makes no promise that generators
// seeded with neighbouring numbers are independent; a hash in front
// makes every name's stream independent of every other's as far as
// SHA-256 is, and named streams cannot overlap the way numbered offsets
// under one seed could. A stream depends on its own name only, so neither
// a hand's cards nor a bot's Rand depends on how many came before.
//
// The labels in use:
//
//	"button"  k = 0:  where a table's button starts
//	"deck"    k:      the cards of hand k (Deck; ChaCha8, deckStream)
//	"entry"   k = e:  the Rand of a table's eth entry, from 0: the first
//	                  players in chair order, then the replacements
func stream(seed uint64, label string, k uint64) *rand.Rand {
	h := digest(seed, label, k)
	return rand.New(rand.NewPCG(binary.BigEndian.Uint64(h[0:8]), binary.BigEndian.Uint64(h[8:16])))
}

// deckStream is the "deck" stream of hand k: ChaCha8 keyed with the name's
// whole digest.
func deckStream(seed uint64, k uint64) *rand.Rand {
	return rand.New(rand.NewChaCha8(digest(seed, "deck", k)))
}

// digest is SHA-256 over the seed, the label's length and bytes, and k,
// each number as 8 bytes big-endian: no two names encode alike.
func digest(seed uint64, label string, k uint64) [sha256.Size]byte {
	b := make([]byte, 0, 24+len(label))
	b = binary.BigEndian.AppendUint64(b, seed)
	b = binary.BigEndian.AppendUint64(b, uint64(len(label)))
	b = append(b, label...)
	b = binary.BigEndian.AppendUint64(b, k)
	return sha256.Sum256(b)
}

// EntryRand is the Rand of a table's entry, from its start.
func EntryRand(seed uint64, entry int) *rand.Rand { return stream(seed, "entry", uint64(entry)) }
