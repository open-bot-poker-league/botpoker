package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/starterbots/internal/fishpool"
	"github.com/open-bot-poker-league/botpoker/starterbots/stickleback/strategy"
)

// buildWasm builds the Go bot in pkg (relative to this folder) as a
// module into dir/name/name.wasm, fishpool.FromDir's layout. A genome
// file, if given, takes the place of Stickleback's genome.json.
func buildWasm(t *testing.T, dir, name, pkg, genomeFile string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	wasm := filepath.Join(dir, name, name+".wasm")
	args := []string{"build", "-trimpath", "-buildvcs=false", "-ldflags=-buildid=", "-buildmode=c-shared", "-o", wasm}
	if genomeFile != "" {
		shipped, err := filepath.Abs("../genome.json")
		if err != nil {
			t.Fatal(err)
		}
		overlay := filepath.Join(t.TempDir(), "overlay.json")
		raw, _ := json.Marshal(map[string]map[string]string{"Replace": {shipped: genomeFile}})
		if err := os.WriteFile(overlay, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-overlay", overlay)
	}
	build := exec.Command("go", append(args, pkg)...)
	build.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return wasm
}

func seatProgram(t *testing.T, name, wasm string) *fishpool.Program {
	t.Helper()
	p, err := fishpool.Compile(context.Background(), fishpool.Fish{Name: name, Wasm: wasm})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// nets plays hands hands with hero in chair ch and copies of perch in the
// others, and is every hand's nets.
func nets(t *testing.T, hero sdk.Bot, perch *fishpool.Program, seed uint64, ch, hands int) [][]int {
	t.Helper()
	players := make([]sdk.Bot, chairs)
	var seated []sdk.Bot
	defer func() {
		for _, b := range seated {
			b.(interface{ Close() error }).Close()
		}
	}()
	for c := range players {
		if c == ch {
			players[c] = hero
			continue
		}
		b, err := perch.Seat()
		if err != nil {
			t.Fatal(err)
		}
		seated = append(seated, b)
		players[c] = b
	}
	var out [][]int
	res, err := session.Play(session.Config{Seed: seed, Players: players, Challenger: ch, HandCap: hands,
		OnHand: func(h session.HandRecord) { out = append(out, slices.Clone(h.Net)) }})
	if err != nil || res.Hands != hands {
		t.Fatalf("%d hands, %v", res.Hands, err)
	}
	return out
}

// The trainer plays the genome natively, but the bot plays it as a module:
// at the same table they play every hand the same, so what the search
// scores is what ships.
func TestNativeMatchesTheModule(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	dir := t.TempDir()
	perch := seatProgram(t, "Perch", buildWasm(t, dir, "perch", "../../perch", ""))
	module := seatProgram(t, "Stickleback", buildWasm(t, dir, "stickleback", "..", ""))
	genes := testGenes(t)
	g := policy(genes, shipped(t, genes))
	for _, seed := range []uint64{3, 4} {
		ch := int(seed % chairs)
		want := nets(t, strategy.New(g), perch, seed, ch, 300)
		bot, err := module.Seat()
		if err != nil {
			t.Fatal(err)
		}
		got := nets(t, bot, perch, seed, ch, 300)
		r := bot.Report()
		bot.Close()
		if r.Fault != nil || r.Decisions == 0 || r.Forfeited() != 0 {
			t.Fatalf("the module: %+v", r)
		}
		for h := range want {
			if !slices.Equal(want[h], got[h]) {
				t.Fatalf("seed %d hand %d: native %v, module %v", seed, h+1, want[h], got[h])
			}
		}
	}
}

// A short run from Starter Bots built into a folder writes a genome the
// bot builds with and plays; it resumes for another generation, and
// refuses to resume against other bots.
func TestAShortRunsGenomeIsABot(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	fish := t.TempDir()
	perchWasm := buildWasm(t, fish, "perch", "../../perch", "")
	buildWasm(t, fish, "bass", "../../bass", "")
	out := filepath.Join(t.TempDir(), "run")
	var stdout, stderr strings.Builder
	args := []string{"--out", out, "--fish-dir", fish, "--fish", "Perch,Bass", "--from", "../genome.json",
		"--size", "4", "--generations", "1", "--hands", "30", "--tables", "1", "--select-tables", "1", "--parallel", "2"}
	if code := run(args, &stdout, &stderr, func(string) string { return "" }); code != 0 {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != filepath.Join(out, "genome.json") {
		t.Fatalf("stdout %q", stdout.String())
	}
	if code := run([]string{"--resume", out, "--generations", "2", "--fish-dir", fish}, &stdout, &stderr, func(string) string { return "" }); code != 0 {
		t.Fatalf("resume: exit %d\n%s", code, stderr.String())
	}
	if n := strings.Count(stderr.String(), "generation 2 of 2"); n != 1 {
		t.Fatalf("the resumed run played generation 2 %d times:\n%s", n, stderr.String())
	}
	// The genome builds into the bot and plays from its module.
	wasm := buildWasm(t, t.TempDir(), "stickleback", "..", filepath.Join(out, "genome.json"))
	bot, err := seatProgram(t, "Stickleback", wasm).Seat()
	if err != nil {
		t.Fatal(err)
	}
	nets(t, bot, seatProgram(t, "Perch", perchWasm), 9, 2, 50)
	r := bot.Report()
	bot.Close()
	if r.Fault != nil || r.Decisions == 0 || r.Forfeited() != 0 || r.Illegal != 0 {
		t.Fatalf("the trained bot: %+v", r)
	}
	// Other bots under the same names are not the run's.
	other := t.TempDir()
	buildWasm(t, other, "perch", "../../bass", "")
	buildWasm(t, other, "bass", "../../bass", "")
	stderr.Reset()
	if code := run([]string{"--resume", out, "--generations", "3", "--fish-dir", other}, &stdout, &stderr, func(string) string { return "" }); code != 1 || !strings.Contains(stderr.String(), "not the ones") {
		t.Fatalf("resume against other bots: exit %d\n%s", code, stderr.String())
	}
}
