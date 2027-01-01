package play

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const chairsGuest = "../arena/testdata/guests/chairs"

// chairLines is what the chairs guest wrote to an output file: for each
// hand it had a decision in, by hand number, the fingerprint it was shown
// in each chair, "-" for none.
func chairLines(t *testing.T, path string) map[int][]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int][]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		var hand int
		head, rest, ok := strings.Cut(line, ": ")
		if _, err := fmt.Sscanf(head, "hand %d", &hand); err != nil || !ok {
			t.Fatalf("%s: line %q", path, line)
		}
		got[hand] = strings.Fields(rest)
	}
	if len(got) == 0 {
		t.Fatalf("%s: no hands", path)
	}
	return got
}

// Every chair's State names the bot in it by its seat's fingerprint, at
// every table of a run, the same at every hand.
func TestStatesNameEachChairsBot(t *testing.T) {
	t.Parallel()
	seats := perches(t, chairsGuest)
	dir := t.TempDir()
	r, err := playAt(t, filepath.Join(dir, "h.sqlite"), t.Context(), [][]Seat{seats, seats}, Options{Hands: 12, Seed: 4, OutputDir: dir}, nil)
	if err != nil || r.Hands != 12 {
		t.Fatalf("%d hands: %v", r.Hands, err)
	}
	var want []string
	for _, s := range seats {
		want = append(want, s.Fingerprint)
	}
	for _, name := range []string{"output-table1.txt", "output-table2.txt"} {
		for hand, chairs := range chairLines(t, filepath.Join(dir, name)) {
			if strings.Join(chairs, " ") != strings.Join(want, " ") {
				t.Errorf("%s, hand %d: chairs %v, want %v", name, hand, chairs, want)
			}
		}
	}
}

// A chair a stand-in plays has no fingerprint: from the first hand for a
// bot that never loaded, and from the hand after it stopped for one that
// stopped. The other chairs keep theirs.
func TestAStandInHasNoFingerprint(t *testing.T) {
	t.Parallel()
	seats := perches(t, chairsGuest)
	seats[2] = Seat{Label: "gone", Fingerprint: fp("gone"), Unavailable: "its files could not be downloaded"}
	seats[4] = Seat{Label: "exits", Fingerprint: fp("exits"), WasmPath: wasm(t, "../arena/testdata/guests/exit")}
	dir := t.TempDir()
	var done doneTables
	if _, err := tablesAt(t, filepath.Join(dir, "h.sqlite"), t.Context(), []Spec{{Seed: 5, Hands: 12, Seats: seats}}, TablesOptions{OutputDir: dir}, done.add, nil); err != nil {
		t.Fatal(err)
	}
	played := done.got[1].Seats[4].Hands // its last hand: it stands up after it
	if played < 1 || played >= 12 {
		t.Fatalf("the exit guest played %d hands", played)
	}
	lines := chairLines(t, filepath.Join(dir, "output-table1.txt"))
	var before, after bool
	for hand, chairs := range lines {
		want := make([]string, len(seats))
		for i, s := range seats {
			want[i] = s.Fingerprint
		}
		want[2] = "-"
		if hand > played {
			want[4] = "-"
			after = true
		} else {
			before = true
		}
		if strings.Join(chairs, " ") != strings.Join(want, " ") {
			t.Errorf("hand %d: chairs %v, want %v", hand, chairs, want)
		}
	}
	if !before || !after {
		t.Fatalf("no decision before or after the stop (%d hands played): %v", played, lines)
	}
}

// A seat whose fingerprint is not one is refused before any bot loads:
// every chair's State would show it.
func TestASeatNeedsAFingerprint(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "fpx", strings.ToUpper(fp("x")), fp("x")[1:]} {
		seats := perches(t, "")
		seats[3].Fingerprint = bad
		var log bytes.Buffer
		_, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), t.Context(), []Spec{{Seed: 5, Hands: 2, Seats: seats}}, TablesOptions{Log: &log}, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "perch-d has no valid fingerprint") || log.Len() != 0 {
			t.Errorf("fingerprint %q: %v\n%s", bad, err, log.String())
		}
	}
}
