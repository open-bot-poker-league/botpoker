package tablelog

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"slices"
	"strconv"
	"strings"
)

// A line's text is one of these. A change to them, or to what the digest
// covers and how, raises Table.PlayFormat.
//
//	try                                           a try begins
//	loaded CHAIR                                  a bot loaded
//	fault HAND CHAIR DECISION DIGEST "KIND" "TEXT"  a bot stopped for good
//	judged CHAIR                                  its one free restart is used
//	hand HAND DIGEST                              a hand ended
//	stopped                                       a clean stop: a try given back
//	differed HAND                                 a replay came out differently there
//
// A line's checksum covers it and the checksum before it, the first of them the
// Table's, so a line that is changed, missing, repeated, moved or from another
// table's log shows. The digest covers all that the table did up to there.
const (
	lineTry      = "try"
	lineLoaded   = "loaded"
	lineFault    = "fault"
	lineJudged   = "judged"
	lineHand     = "hand"
	lineStopped  = "stopped"
	lineDiffered = "differed"
)

type line struct {
	kind   string
	chair  int // loaded, judged
	hand   int // hand, differed
	digest string
	fault  Fault
}

func (ln line) String() string {
	switch ln.kind {
	case lineLoaded, lineJudged:
		return fmt.Sprintf("%s %d", ln.kind, ln.chair)
	case lineDiffered:
		return fmt.Sprintf("%s %d", ln.kind, ln.hand)
	case lineHand:
		return fmt.Sprintf("%s %d %s", ln.kind, ln.hand, ln.digest)
	case lineFault:
		f := ln.fault
		return fmt.Sprintf("%s %d %d %d %s %s %s", ln.kind, f.Hand, f.Chair, f.Decision, ln.digest, strconv.Quote(f.Kind), strconv.Quote(f.Text))
	}
	return ln.kind
}

// parse is the line that String writes as s, and no other.
func parse(s string) (line, error) {
	bad := fmt.Errorf("not a line: %.40q", s)
	kind, rest, _ := strings.Cut(s, " ")
	ln := line{kind: kind}
	var err error
	switch kind {
	case lineTry, lineStopped:
	case lineLoaded, lineJudged:
		ln.chair, err = strconv.Atoi(rest)
	case lineDiffered:
		ln.hand, err = strconv.Atoi(rest)
	case lineHand:
		_, err = fmt.Sscanf(rest, "%d %s", &ln.hand, &ln.digest)
	case lineFault:
		f := &ln.fault
		_, err = fmt.Sscanf(rest, "%d %d %d %s %q %q", &f.Hand, &f.Chair, &f.Decision, &ln.digest, &f.Kind, &f.Text)
	default:
		return ln, bad
	}
	if err != nil || ln.String() != s {
		return ln, bad
	}
	return ln, nil
}

const checkLen = 16

// checksum is the checksum of body after a line whose checksum is prev.
func checksum(prev, body string) string {
	sum := sha256.Sum256([]byte(prev + " " + body))
	return hex.EncodeToString(sum[:checkLen/2])
}

// How a chair's load is settled.
type load int

const (
	notLoaded load = iota
	hasLoaded
	loadFailed
	satOut
)

// savedFault is a fault, and the digest of the table before the call it
// stopped in.
type savedFault struct {
	Fault
	digest string
}

// state is what the lines so far say.
type state struct {
	table      Table
	loads      []load
	loadFaults []Fault // by chair, for those whose load failed
	faults     []savedFault
	hands      []string // each hand's digest
	judged     []bool
	tries      int // begun, less given back
	differed   int
	playing    bool // a try is under way, or was when botpoker stopped
	clean      bool // nothing has begun that isn't saved, if no hand was dealt since
}

func newState(t Table) state {
	n := len(t.Chairs)
	s := state{table: t, loads: make([]load, n), loadFaults: make([]Fault, n), judged: make([]bool, n)}
	for i, c := range t.Chairs {
		if c.SitsOut {
			s.loads[i] = satOut
		}
	}
	return s
}

func (s *state) chair(i int) bool { return i >= 0 && i < len(s.loads) }

// faultNext is whether a bot stopped in the first hand that isn't saved.
func (s *state) faultNext() bool {
	n := len(s.faults)
	return n > 0 && s.faults[n-1].Hand == len(s.hands)+1
}

// noTries is whether a table that nobody plays needs a try and has none.
func (s *state) noTries() bool {
	hands := s.table.Hands
	return s.tries == MaxTries && len(s.hands) < hands && !(len(s.hands) == hands-1 && s.faultNext())
}

// apply takes in the next line. Writing and reading a log share it, so a log
// holds nothing that couldn't be read, and one that couldn't have been
// written isn't.
func (s *state) apply(ln line) error {
	bad := func(why string) error { return fmt.Errorf("%q: %s", ln.kind, why) }
	switch ln.kind {
	case lineTry, lineDiffered:
	case lineHand:
		// A replay may end a hand that a saved fault was the last new thing
		// in: no bot was asked anything, so it has no try.
		if !s.playing && (!s.faultNext() || s.differed == MaxReplays) {
			return bad("no try is under way")
		}
	default:
		if !s.playing {
			return bad("no try is under way")
		}
	}
	clean := false
	switch ln.kind {
	case lineTry:
		if s.tries == MaxTries || s.differed == MaxReplays {
			return bad("none is left")
		}
		if len(s.hands) == s.table.Hands {
			return bad("every hand is played")
		}
		s.tries++
		s.playing = true
	case lineLoaded:
		if !s.chair(ln.chair) || s.loads[ln.chair] != notLoaded {
			return bad("the chair has no load to settle")
		}
		s.loads[ln.chair] = hasLoaded
		clean = true
	case lineFault:
		f := ln.fault
		if !s.chair(f.Chair) {
			return bad("no such chair")
		}
		if f.Decision == 0 {
			if f.Hand != 0 || s.loads[f.Chair] != notLoaded {
				return bad("the chair has no load to settle")
			}
			s.loads[f.Chair], s.loadFaults[f.Chair] = loadFailed, f
			clean = true
			break
		}
		if slices.Contains(s.loads, notLoaded) || f.Hand != len(s.hands)+1 || f.Hand > s.table.Hands || f.Decision < 0 {
			return bad("not in the hand being played")
		}
		if s.loads[f.Chair] != hasLoaded || slices.ContainsFunc(s.faults, func(g savedFault) bool { return g.Chair == f.Chair }) {
			return bad("the chair's bot is already out")
		}
		s.faults = append(s.faults, savedFault{f, ln.digest})
	case lineJudged:
		if !s.chair(ln.chair) || s.judged[ln.chair] {
			return bad("the chair has no free restart")
		}
		s.judged[ln.chair] = true
	case lineHand:
		if slices.Contains(s.loads, notLoaded) || ln.hand != len(s.hands)+1 || ln.hand > s.table.Hands {
			return bad("not the next hand")
		}
		s.hands = append(s.hands, ln.digest)
		clean = true
	case lineStopped:
		if !s.clean {
			return bad("in the middle of something")
		}
		s.tries--
		s.playing = false
	case lineDiffered:
		if s.differed == MaxReplays {
			return bad("the table is lost already")
		}
		s.differed++
		s.playing = false
	default:
		return errors.New("no such line")
	}
	s.clean = clean
	return nil
}

// digest is everything a table did so far. Each part is a letter, how many
// numbers follow, and the numbers, so that no two tables read the same.
type digest struct{ h hash.Hash }

func newDigest(head string) digest {
	d := digest{sha256.New()}
	d.text(head)
	return d
}

func (d digest) add(what byte, ns ...int) {
	b := binary.LittleEndian.AppendUint64([]byte{what}, uint64(len(ns)))
	for _, n := range ns {
		b = binary.LittleEndian.AppendUint64(b, uint64(n))
	}
	d.h.Write(b)
}

func (d digest) text(s string) {
	d.add('T', len(s))
	d.h.Write([]byte(s))
}

func (d digest) cost(c Cost) {
	flags := 0
	if c.Illegal {
		flags |= 1
	}
	if c.Error {
		flags |= 2
	}
	d.add('F', int(c.Fuel), flags)
}

// stop is a bot stopped for good. The text is left out: it is only ever the
// saved one.
func (d digest) stop(f Fault) {
	d.add('X', f.Chair, f.Decision)
	d.text(f.Kind)
}

func (d digest) sum() string { return hex.EncodeToString(d.h.Sum(nil)[:16]) }

func ints[T ~uint8](xs []T) []int {
	ns := make([]int, len(xs))
	for i, x := range xs {
		ns[i] = int(x)
	}
	return ns
}
