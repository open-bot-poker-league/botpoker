package arena

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// guests builds a guest as a wasm bot, once per test run, from
// testdata/guests/<name>.
var guests = struct {
	sync.Mutex
	prog map[string]*Program
}{prog: map[string]*Program{}}

func guest(t testing.TB, name string, flags ...string) *Program {
	t.Helper()
	key := name + " " + strings.Join(flags, " ")
	guests.Lock()
	defer guests.Unlock()
	if p := guests.prog[key]; p != nil {
		return p
	}
	p, err := Compile(buildGuest(t, name, flags...))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	guests.prog[key] = p
	return p
}

// guestDir is where a guest's package is: every test guest is in testdata.
func guestDir(name string) string {
	return filepath.Join("testdata", "guests", name)
}

func buildGuest(t testing.TB, name string, flags ...string) []byte {
	t.Helper()
	wasm, err := Build(guestDir(name), append(slices.Clone(testtier.GuestBuildFlags), flags...)...)
	if err != nil {
		t.Fatal(err)
	}
	return wasm
}
