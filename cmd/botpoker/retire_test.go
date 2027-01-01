package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// Four bots for the retire tests: three of Ada's, two of them with
// fingerprints that start with the same 14 digits, and one of Bea's.
var (
	perchPrint = "aaaaaaaaaaaaaa11" + strings.Repeat("0", 48)
	bassPrint  = "aaaaaaaaaaaaaa22" + strings.Repeat("0", 48)
	pikePrint  = strings.Repeat("b", 64)
	beaPrint   = strings.Repeat("cd", 32)
)

// retireServer is a server where Ada, signed in, has published Perch, Bass
// and Pike, and Bea one bot.
func retireServer(t *testing.T) (*accounts, testEnv) {
	t.Helper()
	a, home, env := signInServer(t)
	saveSignIn(t, home, a.base, a.signIn(t, "Ada"), "Ada")
	at := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	a.own("Ada", client.Entry{Fingerprint: perchPrint, Name: "Perch", Version: "1.0.0", PublishedAt: at})
	a.own("Ada", client.Entry{Fingerprint: bassPrint, Name: "Bass", Version: "2", PublishedAt: at})
	a.own("Ada", client.Entry{Fingerprint: pikePrint, Name: "Pike", Version: "0.1", PublishedAt: at})
	a.own("Bea", client.Entry{Fingerprint: beaPrint, Name: "Not mine", Version: "1", PublishedAt: at})
	return a, env
}

// asked is what the server was asked to retire, and the state of Ada's
// bots, as "fingerprint active".
func (a *accounts) asked() (retires []string, ada []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, b := range a.owned["Ada"] {
		ada = append(ada, fmt.Sprint(b.Fingerprint[:16], " ", b.Active))
	}
	return slices.Clone(a.retires), ada
}

func TestRetireTakesABotOutOfThePool(t *testing.T) {
	t.Parallel()
	a, env := retireServer(t)
	code, out, errw := env.botpoker("retire", perchPrint[:16])
	want := `retired "Perch" 1.0.0, fingerprint aaaaaaaaaaaa
  (in full: ` + perchPrint + `)

It is out of the pool on ` + a.base + `: it is drawn for no more league tables.
This cannot be undone, and the same files cannot be published again: only
a changed bot can be published, as a new one.
You now have 2 of the 10 bots a coach can have in the pool.
`
	if code != exitOK || errw != "" || out != want {
		t.Fatalf("retire: %d\n%s\n%s", code, out, errw)
	}
	if retires, ada := a.asked(); !slices.Equal(retires, []string{perchPrint}) || !slices.Equal(ada, []string{perchPrint[:16] + " false", bassPrint[:16] + " true", pikePrint[:16] + " true"}) {
		t.Fatalf("the server was asked for %v, and Ada's bots are %v", retires, ada)
	}
	if code, out, _ := env.botpoker("bots"); code != exitOK || !strings.Contains(out, "retired") || !strings.HasSuffix(out, "2 in the pool, on "+a.base+"\n") {
		t.Fatalf("bots after a retire: %d\n%s", code, out)
	}

	// Again, as after a lost answer: the same bot, and it says nothing changed.
	code, out, errw = env.botpoker("retire", perchPrint)
	if code != exitOK || errw != "" || !strings.HasPrefix(out, `already retired: "Perch" 1.0.0, fingerprint aaaaaaaaaaaa`) ||
		!strings.Contains(out, "nothing changed") || !strings.HasSuffix(out, "You now have 2 of the 10 bots a coach can have in the pool.\n") {
		t.Fatalf("retire again: %d\n%s\n%s", code, out, errw)
	}
	if retires, _ := a.asked(); !slices.Equal(retires, []string{perchPrint, perchPrint}) {
		t.Fatalf("the server was asked for %v", retires)
	}

	// The other one, by its whole fingerprint in upper case, as JSON.
	code, out, errw = env.botpoker("retire", "--json", strings.ToUpper(bassPrint))
	var got retirement
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("retire --json: %v\n%s", err, out)
	}
	if code != exitOK || errw != "" || got.Fingerprint != bassPrint || got.Name != "Bass" || got.Version != "2" || got.Retired == nil || !*got.Retired || got.AlreadyRetired ||
		got.ActiveBots == nil || *got.ActiveBots != 1 || got.MaxActiveBots == nil || *got.MaxActiveBots != 10 || got.Server != a.base || got.Error != "" {
		t.Fatalf("retire --json: %d %s\n%s", code, out, errw)
	}

	// The last one: a count of 0 is still said.
	if code, out, _ := env.botpoker("retire", "--json", pikePrint[:12]); code != exitOK || !strings.Contains(out, `"active_bots":0,"max_active_bots":10`) {
		t.Fatalf("retire --json of the last bot in the pool: %d %s", code, out)
	}
}

// An empty want means the key must be absent, not null or false.
func checkRetiredJSON(t *testing.T, name, out, want string) {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &fields); err != nil {
		t.Fatalf("%s: decode retire JSON: %v\n%s", name, err, out)
	}
	if got := string(fields["retired"]); got != want {
		t.Errorf("%s: retired JSON = %q, want %q (empty means absent)", name, got, want)
	}
}

// A fingerprint that does not mean exactly one of the coach's own bots
// retires nothing: the server's retire is never asked.
func TestRetireAsksNothingUnlessOneBotIsMeant(t *testing.T) {
	t.Parallel()
	a, env := retireServer(t)
	both := "  " + perchPrint + `  "Perch" 1.0.0, in the pool` + "\n  " + bassPrint + `  "Bass" 2, in the pool` + "\n"
	all := both + "  " + pikePrint + `  "Pike" 0.1, in the pool` + "\n"
	three := []string{perchPrint, bassPrint, pikePrint}
	for _, c := range []struct {
		name, arg  string
		stderr     string
		candidates []string
	}{
		{"a mistyped digit", "aaaaaaaaaaaaaa13",
			"botpoker retire: nothing retired: none of your bots on " + a.base + " has a fingerprint starting aaaaaaaaaaaaaa13. Your bots:\n" + all, three},
		{"digits from inside a fingerprint", perchPrint[2:18],
			"botpoker retire: nothing retired: none of your bots on " + a.base + " has a fingerprint starting aaaaaaaaaaaa1100. Your bots:\n" + all, three},
		{"another coach's bot", beaPrint,
			"botpoker retire: nothing retired: none of your bots on " + a.base + " has a fingerprint starting " + beaPrint + ". Your bots:\n" + all, three},
		{"the start of two", perchPrint[:12],
			"botpoker retire: nothing retired: 2 of your bots on " + a.base + " have a fingerprint starting aaaaaaaaaaaa. Give more of its digits:\n" + both,
			[]string{perchPrint, bassPrint}},
	} {
		code, out, errw := env.botpoker("retire", c.arg)
		if code != exitUsage || out != "" || errw != c.stderr {
			t.Errorf("%s: %d\n%s\n%s", c.name, code, out, errw)
		}
		code, out, _ = env.botpoker("retire", c.arg, "--json")
		var got retirement
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%s, --json: %v\n%s", c.name, err, out)
		}
		var candidates []string
		for _, b := range got.Candidates {
			candidates = append(candidates, b.Fingerprint)
		}
		if code != exitUsage || got.Retired == nil || *got.Retired || got.Fingerprint != "" || !strings.HasPrefix(got.Error, "nothing retired: ") || !slices.Equal(candidates, c.candidates) {
			t.Errorf("%s, --json: %d %s", c.name, code, out)
		}
	}
	if retires, ada := a.asked(); len(retires) != 0 || !slices.Equal(ada, []string{perchPrint[:16] + " true", bassPrint[:16] + " true", pikePrint[:16] + " true"}) {
		t.Fatalf("the server was asked for %v, and Ada's bots are %v", retires, ada)
	}

	// One more digit tells the two apart.
	if code, out, errw := env.botpoker("retire", bassPrint[:15]); code != exitOK || !strings.HasPrefix(out, `retired "Bass" 2,`) {
		t.Fatalf("retire by 15 digits: %d\n%s\n%s", code, out, errw)
	}
	if retires, _ := a.asked(); !slices.Equal(retires, []string{bassPrint}) {
		t.Fatalf("the server was asked for %v", retires)
	}
}

// With as many bots in the pool as a coach can have, a bot of a new name
// is refused;
// retiring one makes room. The retired bot's own files stay refused.
func TestRetireMakesRoomForAPublish(t *testing.T) {
	t.Parallel()
	wasm := bots(t)["six"]
	p, _, env := setup(t)
	p.acc.cap = 1
	var data [2]string
	for i := range data {
		data[i] = t.TempDir()
		os.WriteFile(filepath.Join(data[i], "n"), []byte{byte(i)}, 0o644)
	}
	publish := func(i int) (int, string, string) {
		return env.botpoker("publish", wasm, "--data", data[i], "--name", []string{"Perch", "Bass"}[i], "--version", fmt.Sprintf("%d.0.0", i))
	}
	first, _ := fingerprint.Dir(wasm, data[0])
	if code, out, errw := publish(0); code != exitOK {
		t.Fatalf("the first publish: %d\n%s\n%s", code, out, errw)
	}
	if code, _, errw := publish(1); code != exitNetwork || !strings.HasSuffix(errw, "botpoker publish: the server refused it: you have 1 bots in the pool, the most a coach can have; to make room, retire one with `botpoker retire`, or publish a new version of one of them under its name, which replaces it\n") {
		t.Fatalf("a publish past the cap: %d\n%s", code, errw)
	}
	if code, out, errw := env.botpoker("retire", first.Short()); code != exitOK || !strings.Contains(out, "You now have 0 of the 1 bots a coach can have in the pool.") {
		t.Fatalf("retire: %d\n%s\n%s", code, out, errw)
	}
	if code, out, errw := publish(1); code != exitOK || !strings.Contains(out, "You have 1 of the 1 bots a coach can have published.") {
		t.Fatalf("a publish after the retire: %d\n%s\n%s", code, out, errw)
	}
	code, _, errw := publish(0)
	if code != exitNetwork || !strings.Contains(errw, `not published again: this bot is retired. It was published as "Perch" 0.0.0 by Ada`) || strings.Contains(errw, "botpoker league") {
		t.Fatalf("publishing the retired bot again: %d\n%s", code, errw)
	}
	code, out, _ := env.botpoker("publish", wasm, "--data", data[0], "--name", "Perch", "--version", "0.0.0", "--json")
	var got published
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != exitNetwork || !got.Retired || got.Existing == nil || got.Existing.Fingerprint != first.Hex {
		t.Fatalf("publishing the retired bot again, --json: %d %v\n%s", code, err, out)
	}
	// One still in the pool is refused as before, with how to play it.
	code, out, errw = env.botpoker("publish", wasm, "--data", data[1], "--name", "Bass", "--version", "1.0.0", "--json")
	got = published{}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != exitNetwork || got.Retired || !strings.Contains(errw, "this bot is already published") || !strings.Contains(errw, "botpoker league") {
		t.Fatalf("publishing a bot in the pool again, --json: %d %v\n%s\n%s", code, err, out, errw)
	}
}

// A coach with nothing published is told so.
func TestRetireWithNoBotsPublished(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	saveSignIn(t, home, a.base, a.signIn(t, "Ada"), "Ada")
	a.own("Bea", client.Entry{Fingerprint: beaPrint, Name: "Not mine", Version: "1"})
	code, out, errw := env.botpoker("retire", beaPrint)
	if code != exitUsage || out != "" || errw != "botpoker retire: nothing retired: you have published no bots on "+a.base+"\n" {
		t.Fatalf("retire with no bots: %d\n%s\n%s", code, out, errw)
	}
	if retires, _ := a.asked(); len(retires) != 0 {
		t.Fatalf("the server was asked for %v", retires)
	}
}

// What is not a fingerprint, or is too little of one to tell a bot by,
// is a usage error before the server hears anything.
func TestRetireRefusesWhatIsNotAFingerprint(t *testing.T) {
	t.Parallel()
	a, env := retireServer(t)
	for _, c := range []struct {
		args []string
		says string
	}{
		{nil, "botpoker retire: name the bot's fingerprint, as botpoker bots prints it\n"},
		{[]string{perchPrint, bassPrint}, "botpoker retire: one fingerprint, not also \"" + bassPrint + "\"\n"},
		{[]string{perchPrint[:11]}, "botpoker retire: \"aaaaaaaaaaa\" is not a fingerprint as botpoker bots prints it: 12 to 64 hex digits\n"},
		{[]string{perchPrint + "0"}, "is not a fingerprint as botpoker bots prints it: 12 to 64 hex digits\n"},
		{[]string{"Perch"}, "botpoker retire: \"Perch\" is not a fingerprint as botpoker bots prints it: 12 to 64 hex digits\n"},
		{[]string{"aaaaaaaaaaaaaa1g"}, "is not a fingerprint as botpoker bots prints it: 12 to 64 hex digits\n"},
		{[]string{""}, "botpoker retire: \"\" is not a fingerprint as botpoker bots prints it: 12 to 64 hex digits\n"},
	} {
		code, out, errw := env.botpoker(append([]string{"retire"}, c.args...)...)
		if code != exitUsage || out != "" || !strings.Contains(errw, c.says) || !strings.HasSuffix(errw, "\n\n"+retireUsage+"\n") {
			t.Errorf("retire %q: %d\n%s\n%s", c.args, code, out, errw)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.authorized) != 0 {
		t.Fatalf("the server was asked: %v", a.authorized)
	}
	if code, out, _ := env.botpoker("retire", "-h"); code != exitOK || out != retireUsage+"\n" {
		t.Fatalf("retire -h: %d\n%s", code, out)
	}
}

func TestRetireNeedsASignIn(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	code, out, errw := env.botpoker("retire", perchPrint[:12])
	link := a.base + "/login?code=ABCD-0001"
	if code != exitSignIn || out != "" || errw != needsSignInText("retire", link) {
		t.Fatalf("retire, not signed in: %d\n%s\n%s", code, out, errw)
	}
	code, out, _ = env.botpoker("retire", perchPrint[:12], "--json")
	var got retirement
	if code != exitSignIn || json.Unmarshal([]byte(out), &got) != nil || got.LoginURL != link || got.Retired == nil || *got.Retired {
		t.Fatalf("retire --json, not signed in: %d %s", code, out)
	}
	// A token the server no longer takes: the same, and the token is dropped.
	saveSignIn(t, home, a.base, someToken(t), "Ada")
	code, _, errw = env.botpoker("retire", perchPrint[:12])
	if code != exitSignIn || !strings.Contains(errw, "no longer takes your sign-in") || loadCreds(t, home)[a.base].Token != "" {
		t.Fatalf("retire with a refused token: %d\n%s", code, errw)
	}
	if retires, _ := a.asked(); len(retires) != 0 {
		t.Fatalf("the server was asked for %v", retires)
	}
}

// The server's answer to the retire itself: a refusal is said as one; an
// answer that can't be trusted, or none, leaves the outcome unknown, and
// the command says so.
func TestRetireWhenTheServerRefusesOrItsAnswerIsNotKnown(t *testing.T) {
	t.Parallel()
	// receipt is a retire's 200, with counts as its last fields.
	receipt := func(fp string, active string, counts string) string {
		return fmt.Sprintf(`{"fingerprint":%q,"name":"Perch","version":"1.0.0"%s%s}`, fp, active, counts)
	}
	retired := func(fp string, active string, n, max int) string {
		return receipt(fp, active, fmt.Sprintf(`,"active_bots":%d,"max_active_bots":%d`, n, max))
	}
	for _, c := range []struct {
		name    string
		status  int
		body    string
		code    int
		says    string
		unknown bool
	}{
		{"not the coach's bot any more", 404, `{"error":"no bot of yours has that fingerprint"}`, exitNetwork,
			"botpoker retire: not retired: the server refused: no bot of yours has that fingerprint\n", false},
		{"a server error", 500, `{"error":"the store is down"}`, exitNetwork, "the server answered 500 Internal Server Error: the store is down\n", true},
		{"another bot's fingerprint", 200, retired(bassPrint, `,"active":false`, 1, 10), exitNetwork, "it names fingerprint \"" + bassPrint + "\", not " + perchPrint + "\n", true},
		{"still active", 200, retired(perchPrint, `,"active":true`, 2, 10), exitNetwork, "it does not say the bot is out of the pool\n", true},
		{"active not said", 200, retired(perchPrint, "", 1, 10), exitNetwork, "it does not say the bot is out of the pool\n", true},
		{"no counts", 200, retired(perchPrint, `,"active":false`, 0, 0), exitNetwork, "it counts 0 of 0 bots in the pool\n", true},
		{"a count below 0", 200, retired(perchPrint, `,"active":false`, -1, 10), exitNetwork, "it counts -1 of 10 bots in the pool\n", true},
		{"more than a coach can have", 200, retired(perchPrint, `,"active":false`, 11, 10), exitNetwork, "it counts 11 of 10 bots in the pool\n", true},
		{"count not said", 200, receipt(perchPrint, `,"active":false`, `,"max_active_bots":10`), exitNetwork, "it does not say how many bots are in the pool\n", true},
		{"a null count", 200, receipt(perchPrint, `,"active":false`, `,"active_bots":null,"max_active_bots":10`), exitNetwork, "it does not say how many bots are in the pool\n", true},
		{"not JSON", 200, "retired", exitNetwork, "the server's answer to the retire is not the bot, retired", true},
	} {
		a, env := retireServer(t)
		a.retireAnswer = func() (int, string) { return c.status, c.body }
		code, out, errw := env.botpoker("retire", perchPrint)
		if code != c.code || out != "" || !strings.Contains(errw, c.says) || strings.HasSuffix(errw, unknownRetire+"\n") != c.unknown {
			t.Errorf("%s: %d\n%s\n%s", c.name, code, out, errw)
		}
		code, out, _ = env.botpoker("retire", perchPrint, "--json")
		wantRetired := "false"
		if c.unknown {
			wantRetired = ""
		}
		checkRetiredJSON(t, c.name, out, wantRetired)
		var got retirement
		if err := json.Unmarshal([]byte(out), &got); err != nil || code != c.code || got.ActiveBots != nil || got.Fingerprint != perchPrint || got.Error == "" {
			t.Errorf("%s, --json: %d %v\n%s", c.name, code, err, out)
		}
	}

	// The counts a receipt may honestly carry, at both ends: none left in
	// the pool, and a full pool (the bot was retired before).
	for _, n := range []int{0, 10} {
		a, env := retireServer(t)
		a.retireAnswer = func() (int, string) { return 200, retired(perchPrint, `,"active":false`, n, 10) }
		code, out, errw := env.botpoker("retire", perchPrint)
		if code != exitOK || errw != "" || !strings.HasSuffix(out, fmt.Sprintf("You now have %d of the 10 bots a coach can have in the pool.\n", n)) {
			t.Errorf("a receipt counting %d of 10: %d\n%s\n%s", n, code, out, errw)
		}
	}
}

// A Ctrl-C before the retire is asked retires nothing; a Ctrl-C while the
// server is answering it leaves the outcome unknown, and says so.
func TestRetireInterrupted(t *testing.T) {
	canPressCtrlC(t)
	// While botpoker reads the coach's bots: the retire is never asked.
	var retireAsked atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/my/bots" {
			retireAsked.Store(true)
			http.Error(w, "unexpected", http.StatusTeapot)
			return
		}
		pressCtrlC()
		select { // no answer until the client has given up
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))
	defer srv.Close()
	env := testEnv{state.HomeEnv: filepath.Join(t.TempDir(), "home"), config.ServerEnv: srv.URL}
	saveSignIn(t, env[state.HomeEnv], srv.URL, someToken(t), "Ada")
	code, out, errw := env.botpoker("retire", perchPrint)
	if code != exitInterrupted || out != "" || errw != "botpoker retire: stopped by Ctrl-C\n" || retireAsked.Load() {
		t.Errorf("Ctrl-C reading the bots: %d, retire asked %v\n%s\n%s", code, retireAsked.Load(), out, errw)
	}

	// While the server answers the retire: the outcome is unknown.
	a, env := retireServer(t)
	release := make(chan struct{})
	a.retireAnswer = func() (int, string) {
		pressCtrlC()
		<-release
		return 500, `{"error":"too late"}`
	}
	code, out, errw = env.botpoker("retire", perchPrint, "--json")
	close(release)
	checkRetiredJSON(t, "Ctrl-C during retire", out, "")
	if code != exitInterrupted || !strings.Contains(errw, "stopped by Ctrl-C while asking the server\n") || !strings.HasSuffix(errw, unknownRetire+"\n") {
		t.Errorf("Ctrl-C during the retire: %d\n%s\n%s", code, out, errw)
	}
	if retires, _ := a.asked(); len(retires) != 1 {
		t.Errorf("retires asked: %v", retires)
	}
}
