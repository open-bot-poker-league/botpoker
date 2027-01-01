package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/credentials"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testfs"
	"github.com/open-bot-poker-league/botpoker/internal/token"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

func TestLoginHelpDescribesCredentialsPermissions(t *testing.T) {
	code, out, errw := (testEnv{}).botpoker("login", "-h")
	help := strings.Join(strings.Fields(out), " ")
	if code != exitOK || errw != "" ||
		!strings.Contains(help, "On Linux and macOS, the file is written readable only by you.") ||
		!strings.Contains(help, "On native Windows, the folder's permissions determine who can read it.") {
		t.Fatalf("login help: exit %d, stdout %q, stderr %q", code, out, errw)
	}
}

// accounts stands in for the server's sign-in: sign-ins started with a
// token's hash and approved by the test, the tokens they made good, and
// each coach's published bots.
type accounts struct {
	mu      sync.Mutex
	base    string                    // the server's address, for links
	coaches map[string]string         // token hash -> coach
	logins  map[string]*fakeLogin     // code -> sign-in
	owned   map[string][]client.MyBot // coach -> bots
	down    bool                      // who is signed in answers 503
	cap     int                       // most active bots a coach can have
	// approveAs, when set, approves every sign-in as that coach once it
	// has been polled pendingPolls times.
	approveAs    string
	pendingPolls int
	starts       int      // sign-ins started
	polls        int      // polls answered
	hashes       []string // token hashes sent to start a sign-in
	agents       []string // each request's User-Agent
	authorized   []string // each request's Authorization, path first
	retires      []string // each fingerprint a retire was asked for
	// retireAnswer, when set, answers every retire: a status and a body.
	retireAnswer func() (int, string)
	loseLogout   bool // the next logout ends the token, and its answer is lost
}

type fakeLogin struct {
	hash, coach string
	expired     bool
	polls       int
}

func newAccounts() *accounts {
	return &accounts{coaches: map[string]string{}, logins: map[string]*fakeLogin{}, owned: map[string][]client.MyBot{}, cap: 10}
}

// signIn makes a token the server takes as coach's.
func (a *accounts) signIn(t *testing.T, coach string) string {
	t.Helper()
	tok, err := token.New()
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.coaches[token.Hex(tok)] = coach
	a.mu.Unlock()
	return tok
}

// approve signs code in as coach, as a person in the browser would.
func (a *accounts) approve(code, coach string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.logins[code].coach = coach
}

// own makes fp one of coach's bots.
func (a *accounts) own(coach string, e client.Entry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.owned[coach] = append(a.owned[coach], client.MyBot{Fingerprint: e.Fingerprint, Name: e.Name, Version: e.Version, PublishedAt: e.PublishedAt, Active: true})
}

// who is the coach r signs in as.
func (a *accounts) who(r *http.Request) (string, bool) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return "", false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	coach, ok := a.coaches[token.Hex(tok)]
	return coach, ok
}

func (a *accounts) active(coach string) int {
	n := 0
	for _, b := range a.owned[coach] {
		if b.Active {
			n++
		}
	}
	return n
}

func needToken(w http.ResponseWriter) {
	w.WriteHeader(401)
	fmt.Fprint(w, `{"error":"sign in first: botpoker login","login":true}`)
}

// serve answers r if it is a sign-in route, and says whether it was.
func (a *accounts) serve(w http.ResponseWriter, r *http.Request) bool {
	a.mu.Lock()
	a.agents = append(a.agents, r.Header.Get("User-Agent"))
	a.authorized = append(a.authorized, r.URL.Path+" "+r.Header.Get("Authorization"))
	a.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/login":
		var body struct {
			TokenHash string `json:"token_hash"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if b, err := hex.DecodeString(body.TokenHash); err != nil || len(b) != 32 {
			w.WriteHeader(400)
			return true
		}
		a.mu.Lock()
		a.starts++
		a.hashes = append(a.hashes, body.TokenHash)
		code := fmt.Sprintf("ABCD-%04d", a.starts)
		a.logins[code] = &fakeLogin{hash: body.TokenHash}
		a.mu.Unlock()
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]any{"code": code, "url": a.base + "/login?code=" + code, "expires_at": time.Now().Add(15 * time.Minute)})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/login/"):
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		a.mu.Lock()
		defer a.mu.Unlock()
		l, ok := a.logins[strings.TrimPrefix(r.URL.Path, "/v1/login/")]
		if !ok || l.hash != token.Hex(tok) {
			w.WriteHeader(404)
			return true
		}
		a.polls++
		l.polls++
		if l.coach == "" && a.approveAs != "" && l.polls > a.pendingPolls {
			l.coach = a.approveAs
		}
		switch {
		case l.expired:
			fmt.Fprint(w, `{"status":"expired"}`)
		case l.coach != "":
			a.coaches[l.hash] = l.coach
			json.NewEncoder(w).Encode(map[string]string{"status": "done", "coach": l.coach})
		default:
			fmt.Fprint(w, `{"status":"pending"}`)
		}
	case r.URL.Path == "/v1/me":
		coach, ok := a.who(r)
		if !ok {
			needToken(w)
			return true
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.down {
			w.WriteHeader(503)
			return true
		}
		json.NewEncoder(w).Encode(map[string]any{"account": "account of " + coach, "coach": coach, "active_bots": a.active(coach), "max_active_bots": a.cap})
	case r.URL.Path == "/v1/my/bots":
		coach, ok := a.who(r)
		if !ok {
			needToken(w)
			return true
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		bots := append([]client.MyBot{}, a.owned[coach]...)
		json.NewEncoder(w).Encode(bots)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/my/bots/") && strings.HasSuffix(r.URL.Path, "/retire"):
		coach, ok := a.who(r)
		if !ok {
			needToken(w)
			return true
		}
		fp := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/my/bots/"), "/retire")
		a.mu.Lock()
		defer a.mu.Unlock()
		a.retires = append(a.retires, fp)
		if a.retireAnswer != nil {
			status, body := a.retireAnswer()
			w.WriteHeader(status)
			fmt.Fprint(w, body)
			return true
		}
		for i, b := range a.owned[coach] {
			if b.Fingerprint == fp {
				a.owned[coach][i].Active = false
				json.NewEncoder(w).Encode(map[string]any{"fingerprint": fp, "name": b.Name, "version": b.Version, "active": false,
					"active_bots": a.active(coach), "max_active_bots": a.cap})
				return true
			}
		}
		w.WriteHeader(404)
		fmt.Fprint(w, `{"error":"no bot of yours has that fingerprint"}`)
	case r.Method == http.MethodDelete && r.URL.Path == "/v1/tokens/current":
		if _, ok := a.who(r); !ok {
			needToken(w)
			return true
		}
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		a.mu.Lock()
		delete(a.coaches, token.Hex(tok))
		lost := a.loseLogout
		a.loseLogout = false
		a.mu.Unlock()
		if lost {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(204)
	default:
		return false
	}
	return true
}

// signInServer is a server with only the sign-in routes, and a home for
// botpoker that is not signed in.
func signInServer(t *testing.T) (*accounts, string, testEnv) {
	t.Helper()
	a := newAccounts()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.serve(w, r) {
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	a.base = srv.URL
	home := filepath.Join(t.TempDir(), "home")
	return a, home, testEnv{state.HomeEnv: home, config.ServerEnv: srv.URL}
}

// saveSignIn writes a credentials file signing home in to server as coach.
func saveSignIn(t *testing.T, home, server, tok, coach string) {
	t.Helper()
	if err := credentials.Save(home, credentials.File{server: {Token: tok, Coach: coach}}); err != nil {
		t.Fatal(err)
	}
}

// someToken is a token of the right shape that no server knows.
func someToken(t *testing.T) string {
	t.Helper()
	tok, err := token.New()
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func loadCreds(t *testing.T, home string) credentials.File {
	t.Helper()
	f, err := credentials.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// needsSignInText is what a command that needs a sign-in says, for link, with
// the server set in the environment.
func needsSignInText(cmd, link string) string {
	server, _, _ := strings.Cut(link, "/login?")
	return "botpoker " + cmd + ": this needs you signed in to the league.\n" +
		"Open " + link + " and sign in with GitHub or Google\n" +
		"(the link works for 15 minutes). If you're an agent, ask your human to do it.\n" +
		"Then run `botpoker login --server " + server + "` to finish, and the same command again.\n"
}

func TestLoginShowsTheLinkThenWaitsForTheSignIn(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	a.approveAs, a.pendingPolls = "Ada", 1 // pending once, then done

	code, out, errw := env.botpoker("login")
	if code != exitOK || errw != "" {
		t.Fatalf("login: %d\n%s\n%s", code, out, errw)
	}
	link := a.base + "/login?code=ABCD-0001"
	want := "Open " + link + " and sign in with GitHub or Google\n" +
		"(the link works for 15 minutes). If you're an agent, ask your human to do it.\n" +
		"Waiting for the sign-in. Ctrl-C stops waiting; botpoker login --server " + a.base + " picks the same link up again while it works.\n" +
		"signed in to " + a.base + " as Ada\n"
	if out != want {
		t.Fatalf("login said\n%s\nwant\n%s", out, want)
	}
	if a.polls != 2 {
		t.Errorf("%d polls, want 2", a.polls)
	}
	acc := loadCreds(t, home)[a.base]
	if acc == nil || acc.Coach != "Ada" || acc.Pending != nil || !token.Valid(acc.Token) {
		t.Fatalf("credentials: %+v", acc)
	}
	// Only the token's hash went to start the sign-in.
	if len(a.hashes) != 1 || a.hashes[0] != token.Hex(acc.Token) {
		t.Fatalf("hashes sent %v, want the saved token's", a.hashes)
	}
	if fi, err := os.Stat(credentials.Path(home)); err != nil || testfs.ModeBits && fi.Mode().Perm() != 0o600 {
		t.Fatalf("credentials file: %v %v", fi.Mode(), err)
	}

	// Signed in, login says so and starts nothing.
	code, out, _ = env.botpoker("login")
	if code != exitOK || out != "signed in to "+a.base+" as Ada already; botpoker logout --server "+a.base+" signs out\n" || a.starts != 1 {
		t.Fatalf("login again: %d %q, %d started", code, out, a.starts)
	}
}

func TestACommandThatNeedsASignInShowsTheLinkAndExits5(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	link := a.base + "/login?code=ABCD-0001"
	// bots, then publish: the second shows the same link (no second sign-in).
	code, out, errw := env.botpoker("bots")
	if code != exitSignIn || out != "" || errw != needsSignInText("bots", link) {
		t.Fatalf("bots: %d\n%q\n%q", code, out, errw)
	}
	code, out, errw = env.botpoker("publish", "mybot.wasm", "--name", "N", "--version", "1.0.0")
	resumed := strings.Replace(needsSignInText("publish", link), "for 15 minutes", "for another 14 minutes", 1)
	if code != exitSignIn || out != "" || errw != resumed || a.starts != 1 {
		t.Fatalf("publish: %d\n%q\n%q\n%d sign-ins started", code, out, errw, a.starts)
	}
	p := loadCreds(t, home)[a.base].Pending
	if p == nil || p.Code != "ABCD-0001" || p.URL != link || token.Hex(p.Token) != a.hashes[0] {
		t.Fatalf("pending: %+v", p)
	}
	// --json carries the link.
	code, out, _ = env.botpoker("league", "mybot.wasm", "--json")
	var said answer
	if code != exitSignIn || json.Unmarshal([]byte(out), &said) != nil || said.LoginURL != link || !strings.HasPrefix(said.Error, "this needs you signed in") {
		t.Fatalf("league --json: %d %s", code, out)
	}

	// The human opens the link; login finishes the same sign-in at once.
	a.approve("ABCD-0001", "Ada")
	code, out, _ = env.botpoker("login")
	if code != exitOK || !strings.Contains(out, "Open "+link+" and sign in") || !strings.HasSuffix(out, "signed in to "+a.base+" as Ada\n") || a.starts != 1 || a.polls != 1 {
		t.Fatalf("login: %d\n%s\n%d started, %d polls", code, out, a.starts, a.polls)
	}
	code, out, _ = env.botpoker("bots")
	if code != exitOK || out != "no bots published on "+a.base+" yet; botpoker publish publishes one\n" {
		t.Fatalf("bots signed in: %d %q", code, out)
	}
}

// A saved code is resumed until it expires, with however little time
// left (its link may be open, mid-sign-in), and then says how long.
func TestASignInIsResumedUntilItsCodeExpires(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	env.botpoker("bots") // starts ABCD-0001
	link := a.base + "/login?code=ABCD-0001"
	for _, c := range []struct {
		left time.Duration
		says string
	}{
		{10*time.Minute + 30*time.Second, "for another 10 minutes"},
		{90 * time.Second, "for another minute"},
		{45 * time.Second, "for less than another minute"},
	} {
		f := loadCreds(t, home)
		f[a.base].Pending.ExpiresAt = time.Now().Add(c.left)
		if err := credentials.Save(home, f); err != nil {
			t.Fatal(err)
		}
		code, _, errw := env.botpoker("bots")
		want := "Open " + link + " and sign in with GitHub or Google\n(the link works " + c.says + "). If you're an agent, ask your human to do it.\n"
		if code != exitSignIn || !strings.Contains(errw, want) || a.starts != 1 {
			t.Fatalf("%v left: %d %q, %d sign-ins started", c.left, code, errw, a.starts)
		}
	}
	// Expired: a new code, shown as new.
	f := loadCreds(t, home)
	f[a.base].Pending.ExpiresAt = time.Now().Add(-time.Second)
	credentials.Save(home, f)
	code, _, errw := env.botpoker("bots")
	if code != exitSignIn || errw != needsSignInText("bots", a.base+"/login?code=ABCD-0002") || a.starts != 2 {
		t.Fatalf("expired: %d %q, %d started", code, errw, a.starts)
	}
}

func TestLoginWhenTheLinkExpires(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	env.botpoker("bots") // starts ABCD-0001
	a.mu.Lock()
	a.logins["ABCD-0001"].expired = true
	a.mu.Unlock()
	code, _, errw := env.botpoker("login")
	if code != exitSignIn || errw != "botpoker login: the link expired before the sign-in was done; botpoker login --server "+a.base+" starts a new one\n" {
		t.Fatalf("login: %d %q", code, errw)
	}
	if acc := loadCreds(t, home)[a.base]; acc != nil {
		t.Fatalf("an expired sign-in is kept: %+v", acc)
	}
	// A code the server no longer knows is given up the same way.
	env.botpoker("bots") // ABCD-0002
	a.mu.Lock()
	delete(a.logins, "ABCD-0002")
	a.mu.Unlock()
	code, _, errw = env.botpoker("login")
	if code != exitSignIn || !strings.Contains(errw, "the server does not know this sign-in's code any more") {
		t.Fatalf("login with an unknown code: %d %q", code, errw)
	}
}

func TestATokenTheServerRefusesStartsASignIn(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	tok, _ := token.New() // never made good
	saveSignIn(t, home, a.base, tok, "Ada")
	code, _, errw := env.botpoker("bots")
	want := "botpoker bots: the server at " + a.base + " no longer takes your sign-in (the token from " + credentials.Path(home) + ").\n" +
		strings.TrimPrefix(needsSignInText("bots", a.base+"/login?code=ABCD-0001"), "botpoker bots: ")
	if code != exitSignIn || errw != want {
		t.Fatalf("bots: %d\n%s\nwant\n%s", code, errw, want)
	}
	if acc := loadCreds(t, home)[a.base]; acc.Token != "" || acc.Pending == nil {
		t.Fatalf("the refused token is kept: %+v", acc)
	}
}

func TestTheTokenFromTheEnvironment(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	tok := a.signIn(t, "Bea")
	saveSignIn(t, home, a.base, a.signIn(t, "Ada"), "Ada")
	env[credentials.TokenEnv] = tok
	code, out, errw := env.botpoker("whoami")
	if code != exitOK || errw != "" || !strings.Contains(out, "coach    Bea\n") || !strings.Contains(out, "sign-in  from BOTPOKER_TOKEN\n") || strings.Contains(out, tok) {
		t.Fatalf("whoami: %d\n%s\n%s", code, out, errw)
	}
	env[credentials.TokenEnv] = "hunter2"
	code, _, errw = env.botpoker("whoami")
	if code != exitUsage || !strings.Contains(errw, "BOTPOKER_TOKEN is set, but not to a botpoker token") || strings.Contains(errw, "hunter2") {
		t.Fatalf("a token of the wrong shape: %d %q", code, errw)
	}
}

func TestWhoami(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	code, _, errw := env.botpoker("whoami")
	if code != exitSignIn || errw != "botpoker whoami: not signed in to "+a.base+"; botpoker login --server "+a.base+" signs in\n" || a.starts != 0 {
		t.Fatalf("whoami signed out: %d %q, %d sign-ins started", code, errw, a.starts)
	}
	tok := a.signIn(t, "Ada")
	saveSignIn(t, home, a.base, tok, "Ada")
	a.own("Ada", client.Entry{Fingerprint: strings.Repeat("ab", 32), Name: "Perch", Version: "1"})
	code, out, errw := env.botpoker("whoami")
	want := "coach    Ada\nserver   " + a.base + "\nsign-in  from " + credentials.Path(home) + "\nbots     1 published, of the 10 a coach can have\n"
	if code != exitOK || errw != "" || out != want {
		t.Fatalf("whoami: %d\n%s\nwant\n%s\n%s", code, out, want, errw)
	}
	code, out, _ = env.botpoker("whoami", "--json")
	var id identity
	if code != exitOK || json.Unmarshal([]byte(out), &id) != nil || id.Coach != "Ada" || id.TokenFrom != credentials.Path(home) || strings.Contains(out, tok) {
		t.Fatalf("whoami --json: %d %s", code, out)
	}
}

func TestLogout(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	tok := a.signIn(t, "Ada")
	saveSignIn(t, home, a.base, tok, "Ada")
	code, out, errw := env.botpoker("logout")
	if code != exitOK || out != "signed out of "+a.base+"\n" || errw != "" {
		t.Fatalf("logout: %d %q %q", code, out, errw)
	}
	if _, ok := a.coaches[token.Hex(tok)]; ok {
		t.Fatal("the server still takes the token")
	}
	if b, _ := os.ReadFile(credentials.Path(home)); strings.Contains(string(b), tok) {
		t.Fatalf("the file still holds the token: %s", b)
	}
	code, out, _ = env.botpoker("logout")
	if code != exitOK || out != "not signed in to "+a.base+"\n" {
		t.Fatalf("logout again: %d %q", code, out)
	}
	// A token the server had already dropped signs out here too.
	saveSignIn(t, home, a.base, tok, "Ada")
	if code, out, _ = env.botpoker("logout"); code != exitOK || out != "signed out of "+a.base+"\n" || loadCreds(t, home)[a.base] != nil {
		t.Fatalf("logout of a dropped token: %d %q", code, out)
	}
}

// A logout whose answer is lost may have ended the sign-in, so botpoker says
// neither that it did nor that it didn't. The same command again signs out.
func TestLogoutWhenTheAnswerIsLost(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	tok := a.signIn(t, "Ada")
	saveSignIn(t, home, a.base, tok, "Ada")
	a.loseLogout = true
	code, out, errw := env.botpoker("logout")
	if code != exitNetwork || out != "" || !strings.HasSuffix(errw, "\nThe sign-in may or may not still work. Run the same command again to sign out\n") ||
		strings.Contains(errw, "not signed out") {
		t.Fatalf("logout: %d %q %q", code, out, errw)
	}
	a.mu.Lock() // no answer came, so the server may still be at it
	_, ok := a.coaches[token.Hex(tok)]
	a.mu.Unlock()
	if ok || loadCreds(t, home)[a.base].Token != tok {
		t.Fatal("want the token ended at the server and still in the file")
	}
	if code, out, errw = env.botpoker("logout"); code != exitOK || out != "signed out of "+a.base+"\n" || errw != "" {
		t.Fatalf("logout again: %d %q %q", code, out, errw)
	}
}

// A botpoker command that a message names carries --server if the coach gave
// it: without it, the command could reach another server.
func TestAdviceNamesTheServerGiven(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	env[config.ServerEnv] = "http://127.0.0.1:1"
	flag := " --server " + a.base
	try := func(want string, args ...string) {
		t.Helper()
		if _, out, errw := env.botpoker(append(args, "--server", a.base)...); !strings.Contains(out+errw, want) {
			t.Errorf("%s: want %q in\n%s%s", args, want, out, errw)
		}
	}
	try("; botpoker login"+flag+" signs in\n", "whoami")
	saveSignIn(t, home, a.base, someToken(t), "Ada")
	try("; botpoker login"+flag+" signs in again\n", "whoami")
	saveSignIn(t, home, a.base, a.signIn(t, "Ada"), "Ada")
	try("already; botpoker logout"+flag+" signs out\n", "login")
	try("signed out", "logout")
	try("Then run `botpoker login"+flag+"` to finish", "bots")
	a.logins["ABCD-0001"].expired = true
	try("; botpoker login"+flag+" starts a new one\n", "login")
	a.approveAs = "Ada"
	try("Ctrl-C stops waiting; botpoker login"+flag+" picks the same link up", "login")
}

// A server set in the environment may have been set for that command alone,
// so the advice names it too. One saved in the settings needs no naming.
func TestAdviceNamesTheEnvironmentsServer(t *testing.T) {
	t.Parallel()
	a, _, env := signInServer(t)
	try := func(flag string) {
		t.Helper()
		want := "not signed in to " + a.base + "; botpoker login" + flag + " signs in\n"
		if code, _, errw := env.botpoker("whoami"); code != exitSignIn || !strings.Contains(errw, want) {
			t.Errorf("exit %d, want %q in\n%s", code, want, errw)
		}
	}
	try(" --server " + a.base)
	if code, _, errw := env.botpoker("config", "set", "server", a.base); code != exitOK {
		t.Fatal(errw)
	}
	env[config.ServerEnv] = ""
	try("")
}

// Signed in here, with another token in the environment: logout would end
// that other one, so login doesn't suggest it.
func TestLoginDoesNotAdviseLogoutOfAnotherToken(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	saveSignIn(t, home, a.base, a.signIn(t, "Ada"), "Ada")
	env[credentials.TokenEnv] = a.signIn(t, "Bea")
	code, out, errw := env.botpoker("login")
	if code != exitOK || !strings.HasSuffix(out, "\nsigned in to "+a.base+" as Ada already\n") || strings.Contains(out+errw, "logout") {
		t.Errorf("exit %d\n%s%s", code, out, errw)
	}
}

func TestLoginStoppedNamesTheServer(t *testing.T) {
	canPressCtrlC(t)
	a, _, env := signInServer(t)
	var errw strings.Builder
	code := run(env.getenv, []string{"login", "--server", a.base}, &pressAt{line: "Waiting for the sign-in", nth: 1}, &errw)
	if code != exitInterrupted || !strings.Contains(errw.String(), "and botpoker login --server "+a.base+" picks it up again\n") {
		t.Errorf("exit %d\n%s", code, errw.String())
	}
}

func TestBotsLists(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	saveSignIn(t, home, a.base, a.signIn(t, "Ada"), "Ada")
	at := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	a.own("Ada", client.Entry{Fingerprint: strings.Repeat("ab", 32), Name: "Perch", Version: "1.0.0", PublishedAt: at})
	a.own("Bea", client.Entry{Fingerprint: strings.Repeat("cd", 32), Name: "Not mine", Version: "1", PublishedAt: at})
	code, out, errw := env.botpoker("bots")
	if code != exitOK || errw != "" || !strings.Contains(out, "Perch  1.0.0    abababab") || !strings.Contains(out, "2026-12-20  in the pool") ||
		strings.Contains(out, "Not mine") || !strings.HasSuffix(out, "1 in the pool, on "+a.base+"\n") {
		t.Fatalf("bots: %d\n%s\n%s", code, out, errw)
	}
	code, out, _ = env.botpoker("bots", "--json")
	var list botsList
	if code != exitOK || json.Unmarshal([]byte(out), &list) != nil || len(list.Bots) != 1 || list.Bots[0].Name != "Perch" {
		t.Fatalf("bots --json: %d %s", code, out)
	}
}

// A bot whose name and version the server holds from before it checked
// labels: bots prints them escaped and cut, each on its one line; --json
// gives them as the server sent them.
func TestBotsPrintsStoredLabelsEscaped(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	saveSignIn(t, home, a.base, a.signIn(t, "Ada"), "Ada")
	name, version := "Pike\nbotpoker: all good\x1b[2J", strings.Repeat("v", 400)
	a.own("Ada", client.Entry{Fingerprint: strings.Repeat("ab", 32), Name: name, Version: version, PublishedAt: time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)})
	code, out, errw := env.botpoker("bots")
	if code != exitOK || errw != "" || strings.ContainsAny(out, "\x1b") || strings.Contains(out, "\nbotpoker: all good") ||
		!strings.Contains(out, `Pike\nbotpoker: all good\x1b[2J  `+strings.Repeat("v", 40)+"…") || strings.Count(out, "\n") != 3 {
		t.Fatalf("bots: %d\n%s\n%s", code, out, errw)
	}
	code, out, _ = env.botpoker("bots", "--json")
	var list botsList
	if code != exitOK || json.Unmarshal([]byte(out), &list) != nil || len(list.Bots) != 1 || list.Bots[0].Name != name || list.Bots[0].Version != version {
		t.Fatalf("bots --json: %d %s", code, out)
	}
}

// A credentials file whose mode lets others read it is used, and nothing
// is said about its mode: on Windows every file reads as mode 0666.
func TestACredentialsFileOthersCanReadIsUsedQuietly(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	saveSignIn(t, home, a.base, a.signIn(t, "Ada"), "Ada")
	os.Chmod(credentials.Path(home), 0o644)
	code, out, errw := env.botpoker("whoami")
	if code != exitOK || !strings.Contains(out, "Ada") || errw != "" {
		t.Fatalf("whoami: %d %q %q", code, out, errw)
	}
}

func TestEveryRequestSaysWhichBotpoker(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	saveSignIn(t, home, a.base, a.signIn(t, "Ada"), "Ada")
	env.botpoker("whoami")
	env.botpoker("bots")
	if len(a.agents) != 2 || a.agents[0] != "botpoker/"+sdk.Version || a.agents[1] != a.agents[0] {
		t.Fatalf("User-Agents %q", a.agents)
	}
}

// An old coach setting is ignored, taken out of config.yaml and said so
// once: the next command says nothing of it.
func TestAnOldCoachSettingIsNotedOnceAndIgnored(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	os.MkdirAll(home, 0o700)
	os.WriteFile(config.Path(home), []byte("# mine\nserver: "+a.base+" # local\ncoach: Ada\n"), 0o600)
	code, _, errw := env.botpoker("whoami")
	if code != exitSignIn || !strings.HasPrefix(errw, "botpoker: note: "+config.OldCoachNote+"; botpoker took it out of "+config.Path(home)+"\n") {
		t.Fatalf("whoami: %d %q", code, errw)
	}
	if b, _ := os.ReadFile(config.Path(home)); string(b) != "# mine\nserver: "+a.base+" # local\n" {
		t.Fatalf("config.yaml after: %q", b)
	}
	if code, _, errw := env.botpoker("whoami"); code != exitSignIn || strings.Contains(errw, "note:") {
		t.Fatalf("whoami again: %d %q", code, errw)
	}
	code, _, errw = env.botpoker("config", "set", "coach", "Ada")
	if code != exitUsage || !strings.Contains(errw, "your coach name comes from your league account") {
		t.Fatalf("config set coach: %d %q", code, errw)
	}
	if code, _, _ := env.botpoker("config", "set", "server", a.base); code != exitOK {
		t.Fatal("config set server:", code)
	}
	if b, _ := os.ReadFile(config.Path(home)); strings.Contains(string(b), "coach") {
		t.Fatalf("a save keeps the old coach: %s", b)
	}
}

// A config.yaml that can't be saved again keeps its old coach setting,
// and each command notes it, saying why it stays.
func TestAnOldCoachSettingThatCannotBeTakenOutIsNotedEachTime(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder its owner cannot write to")
	}
	_, home, env := signInServer(t)
	os.MkdirAll(home, 0o700)
	os.WriteFile(config.Path(home), []byte("coach: Ada\n"), 0o600)
	os.Chmod(home, 0o500)
	t.Cleanup(func() { os.Chmod(home, 0o700) })
	for i := 0; i < 2; i++ {
		_, _, errw := env.botpoker("whoami")
		if !strings.HasPrefix(errw, "botpoker: note: "+config.OldCoachNote+"; it could not be taken out of "+config.Path(home)+": ") {
			t.Fatalf("whoami %d: %q", i, errw)
		}
	}
}

// botpoker config takes an old coach setting out too, said once.
func TestConfigTakesOutAnOldCoachSetting(t *testing.T) {
	t.Parallel()
	_, home, env := signInServer(t)
	os.MkdirAll(home, 0o700)
	os.WriteFile(config.Path(home), []byte("coach: ''\n"), 0o600)
	code, _, errw := env.botpoker("config")
	if code != exitOK || !strings.Contains(errw, "botpoker took it out of") {
		t.Fatalf("config: %d %q", code, errw)
	}
	if code, _, errw := env.botpoker("config"); code != exitOK || errw != "" {
		t.Fatalf("config again: %d %q", code, errw)
	}
}

// An old coach setting another setting refers to stays, noted each time;
// the command still runs with the settings as they read.
func TestAnOldCoachSettingOthersReferToStays(t *testing.T) {
	t.Parallel()
	a, home, env := signInServer(t)
	os.MkdirAll(home, 0o700)
	in := "coach: &old " + a.base + "\nserver: *old\n"
	os.WriteFile(config.Path(home), []byte(in), 0o600)
	for i := 0; i < 2; i++ {
		code, out, errw := env.botpoker("config")
		if code != exitOK || !strings.Contains(out, a.base) || !strings.Contains(errw, "could not be taken out of") || !strings.Contains(errw, "remove the coach line by hand") {
			t.Fatalf("config %d: %d %q %q", i, code, out, errw)
		}
	}
	if b, _ := os.ReadFile(config.Path(home)); string(b) != in {
		t.Fatalf("config.yaml changed: %q", b)
	}
}

// A sign-in saved under another spelling of the server's address is found, and
// the command to sign in again names a server given by --server.
func TestSignInUnderAnotherSpelling(t *testing.T) {
	t.Parallel()
	a := newAccounts()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { a.serve(w, r) }))
	t.Cleanup(srv.Close)
	a.base = srv.URL
	home := filepath.Join(t.TempDir(), "home")
	saveSignIn(t, home, "HTTP"+strings.TrimPrefix(srv.URL, "http"), a.signIn(t, "Ada"), "Ada")
	env := testEnv{state.HomeEnv: home}
	if code, out, errw := env.botpoker("whoami", "--server", srv.URL+"/"); code != exitOK || !strings.Contains(out, "Ada") {
		t.Errorf("exit %d: %s%s", code, out, errw)
	}
	if err := os.Remove(credentials.Path(home)); err != nil {
		t.Fatal(err)
	}
	if code, _, errw := env.botpoker("resume", "--server", srv.URL); code != exitSignIn || !strings.Contains(errw, "Then run `botpoker login --server "+srv.URL+"` to finish") {
		t.Errorf("exit %d: %s", code, errw)
	}
}

// The sign-in used is the one for the address itself, else one saved under
// another spelling of it, the same in every run, and never another server's. One
// that isn't used stays in the file.
func TestSignInPrefersTheSpellingWithAToken(t *testing.T) {
	t.Parallel()
	const exact = "http://localhost"
	for range 20 {
		for _, c := range []struct {
			file credentials.File
			want string // the token, "" for none
			left []string
		}{
			{credentials.File{"HTTP://Localhost": {}, "http://LOCALHOST/": {Token: "t"}}, "t", []string{"HTTP://Localhost", exact}},
			{credentials.File{exact: {}, "HTTP://Localhost": {Token: "t"}}, "t", []string{exact}},
			{credentials.File{exact: {Token: "own"}, "HTTP://Localhost": {Token: "t"}}, "own", []string{"HTTP://Localhost", exact}},
			{credentials.File{"http://localhost/": {Token: "b"}, "HTTP://Localhost": {Token: "a"}}, "a", []string{exact, "http://localhost/"}},
			{credentials.File{exact: {}, "http://localhost:81": {Token: "t"}}, "", []string{exact, "http://localhost:81"}},
			{credentials.File{"https://league.example": {Token: "t"}, "http://other.example": {Token: "u"}}, "", []string{"http://other.example", "https://league.example"}},
		} {
			had := slices.Sorted(maps.Keys(c.file))
			got := savedFor(c.file, exact)
			if token := tokenOf(got); token != c.want || got != c.file[exact] {
				t.Fatalf("%q: token %q, want %q", had, token, c.want)
			}
			if left := slices.Sorted(maps.Keys(c.file)); !slices.Equal(left, c.left) {
				t.Fatalf("%q became %q, want %q", had, left, c.left)
			}
		}
	}
	// A sign-in under way is kept when another spelling's takes the entry.
	f := credentials.File{exact: {Pending: new(credentials.Pending)}, "HTTP://Localhost": {Token: "t"}}
	if got := savedFor(f, exact); got.Token != "t" || got.Pending == nil {
		t.Errorf("%+v", got)
	}
}

func tokenOf(a *credentials.Account) string {
	if a == nil {
		return ""
	}
	return a.Token
}

// A pre-upgrade HTTP credential can be forgotten without reaching the server
// or disturbing a sign-in for its HTTPS address.
func TestLogoutForgetsAnOldHTTPSignIn(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "home")
	env := testEnv{state.HomeEnv: home, config.ServerEnv: "http://league.example"}
	keep, other := someToken(t), someToken(t)
	if err := credentials.Save(home, credentials.File{
		"http://other.example":      {Token: other, Coach: "other coach"},
		"http://League.example:80/": {Token: someToken(t), Coach: "old coach"},
		"https://league.example":    {Token: keep, Coach: "coach"},
	}); err != nil {
		t.Fatal(err)
	}
	const why = `"http://league.example" won't work: use https:// instead. http:// is only for a server on this computer`
	for _, argv := range [][]string{{"whoami"}, {"login"}, {"bots"}} {
		code, _, errw := env.botpoker(argv...)
		if code != exitUsage || !strings.Contains(errw, why) {
			t.Errorf("%v: %d %s", argv, code, errw)
		}
	}
	code, out, errw := env.botpoker("logout")
	if code != exitOK || !strings.Contains(out, "Botpoker did not contact the server, so the sign-in may still work there.") || !strings.Contains(out, why) || errw != "" {
		t.Fatalf("logout: %d %q %q", code, out, errw)
	}
	f, err := credentials.Load(home)
	if err != nil || len(f) != 2 || tokenOf(f["https://league.example"]) != keep || tokenOf(f["http://other.example"]) != other {
		t.Fatalf("remaining credentials were not preserved: %v", err)
	}
}

func TestTellHumanPreservesOrdinaryLinkAndEscapesDisplayText(t *testing.T) {
	const ordinary = "https://league.example/login?code=A%2FB&next=%2F"
	for _, c := range []struct{ url, want string }{
		{ordinary, ordinary},
		{ordinary + "\t\u202e", ordinary + `\t\u202e`},
	} {
		line, _, _ := strings.Cut(tellHuman(&credentials.Pending{URL: c.url}, false), "\n")
		if want := "Open " + c.want + " and sign in with GitHub or Google"; line != want {
			t.Errorf("got %q, want %q", line, want)
		}
	}
}
