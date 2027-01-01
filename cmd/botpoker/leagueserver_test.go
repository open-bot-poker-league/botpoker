package main

import (
	"archive/tar"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/sessionid"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/wasmgen"
)

// leagueBot is a bot on the stand-in league server, and its files here.
type leagueBot struct {
	entry      client.Entry
	wasm, data string
}

// leagueServer is a stand-in server: a pool, its bots' files, and league
// sessions: the one open, the tables uploaded to it, the abandons.
type leagueServer struct {
	mu    sync.Mutex
	bots  map[string]leagueBot
	acc   *accounts       // its sign-in; sessions are the signed-in coach's
	gone  map[string]bool // retired after the pool was listed, files removed: 410
	busy  map[string]int  // how many more times each bot's files answer 503
	asked map[string]int  // times each bot's module was asked for

	tables    int                            // a session's tables; 0 for 3
	hands     int                            // each table's hands; 0 for 40
	handsAt   map[int]int                    // table n's hands, past hands
	defenders []string                       // the five a session seats; nil for the five other coaches' bots first by fingerprint
	peaks     map[string]int64               // the session's memory peaks, by fingerprint
	refuse    func() (int, string)           // when set, answers every POST /v1/sessions
	answer    func(n, try int) (int, string) // when set, answers each try of table n's upload (0 for the default; or noAnswer, holdAnswer)
	posted    func(n int)                    // when set, called as each upload arrives
	answered  func(n int)                    // when set, called once each upload has its answer
	asking    func(path string)              // when set, called as the pool or a bot's files are asked for
	issuing   func()                         // if set, called as a session is issued

	open       *client.Session           // the open session
	owner      string                    // whose the sessions are
	over       map[string]client.Session // those closed, with how their tables stand
	killed     atomic.Bool               // botpoker was killed: nothing it still asks gets an answer
	proxy      bool                      // a 404 that isn't the server's answers every question about sessions
	starts     []string                  // the key of every start asked, in order
	poolless   bool                      // the pool is empty
	signedOut  bool                      // every session route answers 401
	noStart    bool                      // starts are done but lose their answer
	proxied    int                       // when set, starts are done, but a proxy answers them, with this status
	down       bool                      // the session routes answer 503
	closing    func()                    // if set, called once as a session is given up, with mu held
	mute       bool                      // a session is given up, and the answer is lost
	expiresIn  time.Duration             // how long a session is open, a day if 0
	noWord     bool                      // a session asked for by its ID answers 503
	failing    int                       // how many more times /current answers 503
	returned   map[int][]byte            // the open session's tables taken, their bodies
	issued     int                       // sessions issued
	lastIssued *client.Session           // the last one
	uploads    []tableUploaded           // every upload asked, in order
	tries      map[int]int               // tries of each table's upload
	abandons   []int                     // each session given up: its count of missing tables
	cooldown   time.Duration             // when set, an abandon with tables missing answers a cooldown this long from now
	kept       []tableUploaded           // the uploads taken: a table's body once, however often it is sent
}

// tableUploaded is one upload the server was asked to take.
type tableUploaded struct {
	n    int
	raw  []byte
	body client.TableUpload
}

// counted is the tables the server took, by number, the bodies it kept.
func (s *leagueServer) counted() map[int]client.TableUpload {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[int]client.TableUpload{}
	for _, u := range s.kept {
		out[u.n] = u.body
	}
	return out
}

func (s *leagueServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.killed.Load() {
		cut(w)
		return
	}
	if s.acc != nil && s.acc.serve(w, r) {
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/sessions") {
		s.mu.Lock()
		out := s.signedOut
		s.mu.Unlock()
		if _, ok := s.acc.who(r); !ok || out {
			needToken(w)
			return
		}
		s.session(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.asking != nil {
		s.asking(r.URL.Path)
	}
	switch {
	case r.URL.Path == "/v1/pool":
		var pool []client.Entry
		for _, b := range s.bots {
			if s.poolless {
				break
			}
			pool = append(pool, b.entry)
		}
		json.NewEncoder(w).Encode(pool)
	case strings.HasPrefix(r.URL.Path, "/v1/bots/"):
		parts := strings.Split(r.URL.Path, "/")
		if parts[4] == "wasm" {
			if s.asked == nil {
				s.asked = map[string]int{}
			}
			s.asked[parts[3]]++
		}
		if s.busy[parts[3]] > 0 {
			s.busy[parts[3]]--
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, "busy")
			return
		}
		if s.gone[parts[3]] {
			w.WriteHeader(http.StatusGone)
			fmt.Fprint(w, `{"error":"bot x was retired, and its files are no longer kept"}`)
			return
		}
		b := s.bots[parts[3]]
		if parts[4] == "wasm" {
			http.ServeFile(w, r, b.wasm)
			return
		}
		tw := tar.NewWriter(w)
		ents, _ := os.ReadDir(b.data)
		for _, e := range ents {
			body, _ := os.ReadFile(filepath.Join(b.data, e.Name()))
			tw.WriteHeader(&tar.Header{Name: e.Name(), Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
			tw.Write(body)
		}
		tw.Close()
	default:
		w.WriteHeader(404)
	}
}

// session answers the session routes.
func (s *leagueServer) session(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/v1/sessions")
	s.mu.Lock()
	down := s.down
	if s.open != nil && !time.Now().Before(s.open.ExpiresAt) {
		s.close("expired")
	}
	coach, _ := s.acc.who(r)
	yours := s.owner == "" || s.owner == coach
	id, isOwn := strings.CutPrefix(path, "/")
	isOwn = isOwn && r.Method == http.MethodGet && id != "current"
	if path == "/current" && s.failing > 0 {
		s.failing--
		down = true
	}
	s.mu.Unlock()
	switch {
	case down:
		w.WriteHeader(503)
		fmt.Fprint(w, `{"error":"down"}`)
	case s.proxy && r.Method == http.MethodGet:
		http.NotFound(w, r)
	case isOwn:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.noWord {
			w.WriteHeader(503)
		} else if s.open != nil && s.open.ID == id && yours {
			json.NewEncoder(w).Encode(s.current())
		} else if sess, ok := s.over[id]; ok && yours {
			json.NewEncoder(w).Encode(sess)
		} else {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":"no such session","no_session":true}`)
		}
	case r.Method == http.MethodPost && path == "":
		s.issue(w, r)
	case r.Method == http.MethodGet && path == "/current":
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.open == nil || !yours {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":"no session open","none_open":true}`)
			return
		}
		json.NewEncoder(w).Encode(s.current())
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/abandon"):
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closing != nil {
			s.closing()
			s.closing = nil
		}
		if s.lastIssued == nil || path != "/"+s.lastIssued.ID+"/abandon" {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":"no such league session or table"}`)
			return
		}
		missing := len(s.lastIssued.Tables) - len(s.returned)
		if s.open != nil && s.open.ID == s.lastIssued.ID { // else it has closed: the answer is the same
			s.close("abandoned")
			s.abandons = append(s.abandons, missing)
		}
		if s.mute { // Go's client doesn't send it again by itself
			cut(w)
			return
		}
		if s.cooldown > 0 && missing > 0 {
			json.NewEncoder(w).Encode(map[string]any{"missing": missing, "cooldown_until": time.Now().Add(s.cooldown)})
			return
		}
		fmt.Fprintf(w, `{"missing":%d}`, missing)
	case r.Method == http.MethodPost && strings.Contains(path, "/tables/"):
		s.upload(w, r, path)
	default:
		w.WriteHeader(404)
	}
}

// current is the open session, each table with its status; s.mu is held.
func (s *leagueServer) current() client.Session {
	cur := *s.open
	cur.State = "open"
	cur.Tables = slices.Clone(cur.Tables)
	for i := range cur.Tables {
		cur.Tables[i].Status = "issued"
		if raw, ok := s.returned[cur.Tables[i].N]; ok {
			cur.Tables[i].Status, cur.Tables[i].BodySHA256 = "returned", fmt.Sprintf("%x", sha256.Sum256(raw))
		}
	}
	return cur
}

// close closes the open session; s.mu is held.
func (s *leagueServer) close(state string) {
	sess := s.current()
	sess.State, sess.ClosedAt = state, time.Now()
	for i := range sess.Tables {
		if sess.Tables[i].Status == "issued" {
			sess.Tables[i].Status = "missing"
		}
	}
	if s.over == nil {
		s.over = map[string]client.Session{}
	}
	s.over[sess.ID], s.open = sess, nil
}

// proxyPage is what a proxy says in the league's place.
const proxyPage = "<html>no such page</html>"

// issue is POST /v1/sessions.
func (s *leagueServer) issue(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Challenger string `json:"challenger"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	defer s.mu.Unlock()
	key := r.Header.Get("Idempotency-Key")
	s.starts = append(s.starts, key)
	coach, _ := s.acc.who(r)
	id := sessionid.Of(key, "account of "+coach)
	if s.open != nil && s.open.ID == id {
		if s.noStart { // Go's client sends a start with a key again by itself
			cut(w)
			return
		}
		json.NewEncoder(w).Encode(s.current())
		return
	}
	if s.refuse != nil {
		status, text := s.refuse()
		w.WriteHeader(status)
		fmt.Fprint(w, text)
		return
	}
	if s.open != nil {
		w.WriteHeader(409)
		json.NewEncoder(w).Encode(map[string]any{"error": "you have a session open", "open_session": client.OpenSession{ID: s.open.ID,
			Challenger: s.open.Challenger, Name: "mine", Version: "1.0.0", TablesOpen: len(s.open.Tables) - len(s.returned), ExpiresAt: s.open.ExpiresAt}})
		return
	}
	defenders := s.defenders
	if len(defenders) == 0 {
		coach := s.bots[body.Challenger].entry.Coach
		for fp, b := range s.bots {
			if b.entry.Coach != coach {
				defenders = append(defenders, fp)
			}
		}
		slices.Sort(defenders)
		defenders = defenders[:5]
	}
	s.issued++
	sess := client.Session{ID: id, Challenger: body.Challenger, Defenders: defenders, ExpiresAt: time.Now().Add(cmp.Or(s.expiresIn, 24*time.Hour)), MemoryPeaks: s.peaks}
	for _, fp := range append([]string{body.Challenger}, defenders...) {
		e := s.bots[fp].entry
		sess.Bots = append(sess.Bots, client.SessionBot{Fingerprint: fp, Name: e.Name, Version: e.Version, WasmBytes: e.WasmBytes, DataBytes: e.DataBytes})
	}
	tables, hands := cmp.Or(s.tables, 3), cmp.Or(s.hands, 40)
	for n := 1; n <= tables; n++ {
		seats := []string{body.Challenger}
		for j := range 5 {
			seats = append(seats, defenders[(j+n)%5])
		}
		sess.Tables = append(sess.Tables, client.Ticket{N: n, Seed: uint64(1000 + n), Hands: cmp.Or(s.handsAt[n], hands), Seats: seats})
	}
	if s.issuing != nil {
		s.issuing()
	}
	s.open, s.owner, s.lastIssued, s.returned = &sess, coach, &sess, map[int][]byte{}
	if s.noStart {
		cut(w)
		return
	}
	if s.proxied != 0 {
		w.WriteHeader(s.proxied)
		fmt.Fprint(w, proxyPage)
		return
	}
	w.WriteHeader(201)
	json.NewEncoder(w).Encode(sess)
}

// What an answer func may give for a try instead of a status: the
// connection closed with no answer, or no answer until botpoker gives up.
const (
	noAnswer   = -1
	holdAnswer = -2
)

// upload is POST /v1/sessions/{id}/tables/{n}.
func (s *leagueServer) upload(w http.ResponseWriter, r *http.Request, path string) {
	id, nText, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/tables/")
	n, _ := strconv.Atoi(nText)
	raw, _ := io.ReadAll(r.Body)
	var body client.TableUpload
	json.Unmarshal(raw, &body)
	s.mu.Lock()
	u := tableUploaded{n: n, raw: raw, body: body}
	s.uploads = append(s.uploads, u)
	if s.tries == nil {
		s.tries = map[int]int{}
	}
	s.tries[n]++
	try := s.tries[n]
	posted, answer := s.posted, s.answer
	if s.answered != nil {
		defer s.answered(n)
	}
	s.mu.Unlock()
	if posted != nil {
		posted(n)
	}
	if answer != nil {
		switch status, text := answer(n, try); status {
		case 0:
		case noAnswer: // the request arrived; its answer is lost
			cut(w)
			return
		case holdAnswer:
			<-r.Context().Done()
			return
		default:
			w.WriteHeader(status)
			fmt.Fprint(w, text)
			return
		}
	}
	for c, st := range body.Seats {
		if limits.FaultSize(st.Fault) > limits.FaultBytes { // as the server checks it
			w.WriteHeader(400)
			fmt.Fprintf(w, `{"error":"chair %d's fault text is over %d bytes as a JSON string","bad_table":true}`, c, limits.FaultBytes)
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.returned[n]; ok && s.lastIssued.ID == id && string(old) == string(raw) { // even once the session has closed
		fmt.Fprintf(w, `{"table":"%s/%d","counted":true}`, id, n)
		return
	}
	if s.open == nil || s.open.ID != id {
		w.WriteHeader(410)
		fmt.Fprint(w, `{"error":"too late: it scores as missing","too_late":true}`)
		return
	}
	if _, ok := s.returned[n]; ok {
		w.WriteHeader(409)
		fmt.Fprint(w, `{"error":"another body","returned":true}`)
		return
	}
	s.returned[n] = raw
	s.kept = append(s.kept, u)
	if len(s.returned) == len(s.open.Tables) {
		s.close("done")
	}
	w.WriteHeader(201)
	fmt.Fprintf(w, `{"table":"%s/%d","counted":true}`, id, n)
}

var (
	exitOnce sync.Once
	exitWasm string
	exitErr  error
)

// exitingBot builds the arena's test guest that panics every tenth decision.
func exitingBot(t *testing.T) string {
	t.Helper()
	exitOnce.Do(func() {
		dir, err := os.MkdirTemp(testDir, "league-")
		if err != nil {
			exitErr = err
			return
		}
		exitWasm = filepath.Join(dir, "exit.wasm")
		cmd := exec.Command("go", "build", "-buildmode=c-shared", "-o", exitWasm, "../../internal/arena/testdata/guests/exit")
		cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
		if out, err := cmd.CombinedOutput(); err != nil {
			exitErr = fmt.Errorf("%v: %s", err, out)
		}
	})
	if exitErr != nil {
		t.Fatal(exitErr)
	}
	return exitWasm
}

// add puts a bot on the server: wasm with one data file naming it, so
// each bot has its own fingerprint.
func (s *leagueServer) add(t *testing.T, name, wasm string) leagueBot {
	t.Helper()
	return s.addBy(t, name, limits.TeamCoach, wasm, false)
}

// addAs is add, coach's.
func (s *leagueServer) addAs(t *testing.T, coach, name, wasm string) leagueBot {
	t.Helper()
	return s.addBy(t, name, coach, wasm, false)
}

// addBy is add, coach's, and a Starter Bot if beginner is set.
func (s *leagueServer) addBy(t *testing.T, name, coach, wasm string, beginner bool) leagueBot {
	t.Helper()
	data := filepath.Join(t.TempDir(), name)
	os.Mkdir(data, 0o755)
	os.WriteFile(filepath.Join(data, "name.txt"), []byte(name), 0o644)
	p, err := fingerprint.Dir(wasm, data)
	if err != nil {
		t.Fatal(err)
	}
	b := leagueBot{entry: client.Entry{Fingerprint: p.Hex, Name: name, Version: "1.0.0", Coach: coach, Beginner: beginner, WasmBytes: p.WasmBytes, DataBytes: p.DataBytes}, wasm: wasm, data: data}
	s.mu.Lock()
	s.bots[p.Hex] = b
	s.mu.Unlock()
	if s.acc != nil {
		s.acc.own(b.entry.Coach, b.entry)
	}
	return b
}

// leagueSetup starts a server with seven published Perches and a home for
// botpoker; the first Perch is the coach's and the rest are OBPL Team's.
func leagueSetup(t *testing.T) (*leagueServer, leagueBot, string, testEnv) {
	t.Helper()
	return leagueOf(t, bots(t)["six"])
}

// smallBot is the path of a bot that costs little to play (wasmgen.Dice), for
// the tests that aren't about the bots.
var smallBot = sync.OnceValues(func() (string, error) {
	mod, err := wasmgen.Dice()
	if err != nil {
		return "", err
	}
	path := filepath.Join(filepath.Dir(testHome), "small.wasm")
	return path, os.WriteFile(path, mod, 0o600)
})

// leagueOf is leagueSetup with seven copies of the bot at path.
func leagueOf(t *testing.T, path string) (*leagueServer, leagueBot, string, testEnv) {
	t.Helper()
	s := &leagueServer{bots: map[string]leagueBot{}, acc: newAccounts()}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.acc.base = srv.URL
	home := filepath.Join(must(filepath.EvalSymlinks(t.TempDir())), "home") // as botpoker report names it: a Mac's temporary folder is behind a link
	saveSignIn(t, home, srv.URL, s.acc.signIn(t, "c"), "c")                 // the challenger’s coach
	mine := s.addAs(t, "c", "mine", path)
	for i := 1; i < 7; i++ {
		s.add(t, fmt.Sprint("perch", i), path)
	}
	return s, mine, home, testEnv{state.HomeEnv: home, config.ServerEnv: srv.URL}
}

// leagueRun runs league with args, and reads its --json results.
func leagueRun(t *testing.T, env testEnv, args ...string) (int, report.Results, string) {
	t.Helper()
	code, out, errw := env.botpoker(append(append([]string{"league"}, args...), "--json")...)
	var r report.Results
	var open answer
	err := json.Unmarshal([]byte(out), &open)
	if err == nil && open.Error != "" { // it stays open, and its report is only in its folder
		r, err = report.Read(open.ResultsPath)
	} else if err == nil {
		err = json.Unmarshal([]byte(out), &r)
	}
	if err != nil {
		t.Fatalf("exit %d, %v: %q\n%s", code, err, out, errw)
	}
	return code, r, errw
}

// issuedSession is the last session issued, as the coach was sent it.
func (s *leagueServer) issuedSession(t *testing.T) client.Session {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastIssued == nil {
		t.Fatal("no session issued")
	}
	return *s.lastIssued
}

func glob(t *testing.T, pattern string) []string {
	t.Helper()
	got, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func must[T any](x T, err error) T {
	if err != nil {
		panic(err)
	}
	return x
}

func readText(path string) (string, error) {
	b, err := os.ReadFile(path)
	return string(b), err
}
