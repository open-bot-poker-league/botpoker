package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
)

// answering is a server that answers every request with status and body,
// and keeps what it was asked.
type answering struct {
	mu     sync.Mutex
	asked  []string // method and path
	keys   []string // the Idempotency-Key
	bodies [][]byte
}

func answer(t *testing.T, status int, body string) (*Client, *answering) {
	t.Helper()
	a := &answering{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		a.mu.Lock()
		a.asked = append(a.asked, r.Method+" "+r.URL.EscapedPath())
		a.bodies = append(a.bodies, b)
		a.keys = append(a.keys, r.Header.Get("Idempotency-Key"))
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c.WithToken("tok"), a
}

func fp(c byte) string { return strings.Repeat(string(c), 64) }

const startKey = "00000000000000000000000000000000000000000000000000000000000000aa"

// issued is a whole session for challenger fp('a') with n tables.
func issued(n int) Session {
	s := Session{ID: "s1", ExpiresAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Challenger: fp('a'), Defenders: []string{fp('b'), fp('c'), fp('d'), fp('e'), fp('f')}}
	for _, b := range append([]string{s.Challenger}, s.Defenders...) {
		s.Bots = append(s.Bots, SessionBot{Fingerprint: b, Name: "bot " + b[:1], Version: "1", WasmBytes: 9})
	}
	for i := 1; i <= n; i++ {
		seats := []string{fp('a')}
		for j := range 5 {
			seats = append(seats, s.Defenders[(j+i)%5])
		}
		s.Tables = append(s.Tables, Ticket{N: i, Seed: uint64(1<<60 + i), Hands: 600, Seats: seats})
	}
	return s
}

func asJSON(t *testing.T, v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestStartSessionChecksTheSession(t *testing.T) {
	c, a := answer(t, http.StatusCreated, asJSON(t, issued(3)))
	s, err := c.StartSession(context.Background(), fp('a'), startKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Tables) != 3 || s.Tables[2].Seed != 1<<60+3 || a.asked[0] != "POST /v1/sessions" || a.keys[0] != startKey || string(a.bodies[0]) != `{"challenger":"`+fp('a')+`"}` {
		t.Fatalf("session %+v, asked %v %s", s, a.asked, a.bodies)
	}
	for _, c := range []struct {
		name string
		bad  func(*Session)
		says string
	}{
		{"no id", func(s *Session) { s.ID = "" }, "session id"},
		{"an id with a slash", func(s *Session) { s.ID = "a/b" }, "session id"},
		{"another challenger", func(s *Session) { s.Challenger = fp('b') }, "its challenger"},
		{"four defenders", func(s *Session) { s.Defenders = s.Defenders[:4] }, "4 defenders"},
		{"a defender twice", func(s *Session) { s.Defenders[4] = fp('b') }, "six different"},
		{"the challenger as a defender", func(s *Session) { s.Defenders[0] = fp('a') }, "six different"},
		{"not a fingerprint", func(s *Session) { s.Defenders[0] = "B" + fp('b')[1:] }, "six different"},
		{"no bots", func(s *Session) { s.Bots = nil }, "0 of its 6 bots"},
		{"bots in another order", func(s *Session) { s.Bots[1], s.Bots[2] = s.Bots[2], s.Bots[1] }, "bot 2 is described"},
		{"a bot of no size", func(s *Session) { s.Bots[3].WasmBytes = 0 }, "bot 4 is described"},
		{"a bot too large", func(s *Session) { s.Bots[3].DataBytes = limits.DataBytes + 1 }, "bot 4 is described"},
		{"no tables", func(s *Session) { s.Tables = nil }, "no tables"},
		{"tables out of order", func(s *Session) { s.Tables[0].N, s.Tables[1].N = 2, 1 }, "table 1 is numbered 2"},
		{"more tables than the league's", func(s *Session) { *s = issued(limits.SessionTables + 1) }, "it has 21 tables, and this botpoker plays at most 20. Update botpoker: "},
		{"more hands than the league's", func(s *Session) { s.Tables[2].Hands = limits.SessionHands + 1 }, "table 3 has 601 hands, and this botpoker plays at most 600. Update botpoker: "},
		{"no end", func(s *Session) { s.ExpiresAt = time.Time{} }, "doesn't say when it ends"},
		{"no seed", func(s *Session) { s.Tables[1].Seed = 0 }, "table 2 has no seed"},
		{"no hands", func(s *Session) { s.Tables[1].Hands = 0 }, "0 hands"},
		{"the challenger not in chair 0", func(s *Session) {
			s.Tables[0].Seats[0], s.Tables[0].Seats[1] = s.Tables[0].Seats[1], s.Tables[0].Seats[0]
		}, "chair 0"},
		{"five seats", func(s *Session) { s.Tables[0].Seats = s.Tables[0].Seats[:5] }, "chair 0"},
		{"a bot not of the session", func(s *Session) { s.Tables[2].Seats[3] = fp('9') }, "not the session's six"},
	} {
		s := issued(3)
		c.bad(&s)
		cl, _ := answer(t, http.StatusCreated, asJSON(t, s))
		_, err := cl.StartSession(context.Background(), fp('a'), startKey)
		if !errors.Is(err, ErrBadSession) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestRefusals(t *testing.T) {
	open := `{"error":"you have a session open","open_session":{"id":"s9","challenger":"` + fp('a') + `","name":"Bot","version":"1","tables_open":17,"expires_at":"2027-01-01T00:00:00Z"}}`
	for _, c := range []struct {
		status int
		body   string
		want   string
	}{
		{409, open, "open_session"},
		{409, `{"error":"over","session_closed":{"id":"s8","state":"expired","closed_at":"2027-01-01T00:00:00Z","missing":3,"tables":20}}`, "session_closed"},
		{409, `{"error":"retired","retired":true}`, "retired"},
		{409, `{"error":"too small","pool":true}`, "pool"},
		{409, `{"error":"another body","returned":true}`, "returned"},
		{409, `{"error":"something else"}`, ""},
		{409, `{"error":"x","retired":false}`, ""},
		{403, `{"error":"x","pool":true}`, ""},
		{400, `{"error":"chair 2","bad_table":true}`, "bad_table"},
		{413, `{"error":"too big","bad_table":true}`, "bad_table"},
		{410, `{"error":"too late","too_late":true}`, "too_late"},
		{400, `{"error":"chair 2"}`, ""},
		{404, `{"error":"x","bad_table":true}`, ""},
		{410, "<html>gone</html>", ""},
		{400, `{"error":"x","bad_table":"false"}`, ""},
		{409, `{"error":"x","retired":{}}`, ""},
		{409, `{"error":"x","open_session":true}`, ""},
		{409, `{"error":"x","session_closed":"s8"}`, ""},
		{409, `{"error":"x","session_closed":null}`, ""},
	} {
		cl, _ := answer(t, c.status, c.body)
		_, err := cl.StartSession(context.Background(), fp('a'), startKey)
		if got := Refusal(err); got != c.want {
			t.Errorf("%d %s: %q, want %q", c.status, c.body, got, c.want)
		}
		o, ok := OpenSessionOf(err)
		if ok != (c.want == "open_session") || (ok && (o.ID != "s9" || o.TablesOpen != 17 || o.Name != "Bot")) {
			t.Errorf("%s: open session %+v %v", c.body, o, ok)
		}
		over, ok := ClosedSessionOf(err)
		if ok != (c.want == "session_closed") || (ok && (over.ID != "s8" || over.Missing != 3 || over.Tables != 20)) {
			t.Errorf("%s: closed session %+v %v", c.body, over, ok)
		}
	}
}

func TestUploadTable(t *testing.T) {
	body := []byte(`{"hands":600}`)
	cl, a := answer(t, http.StatusCreated, `{"table":"s1/7","counted":true}`)
	if err := cl.UploadTable(context.Background(), "s1", 7, body); err != nil {
		t.Fatal(err)
	}
	if a.asked[0] != "POST /v1/sessions/s1/tables/7" || !bytes.Equal(a.bodies[0], body) {
		t.Fatalf("asked %v %s", a.asked, a.bodies[0])
	}
	for _, reply := range []string{`{"table":"s1/8","counted":true}`, `{"table":"s1/7"}`, `{}`} {
		cl, _ := answer(t, http.StatusOK, reply)
		if err := cl.UploadTable(context.Background(), "s1", 7, body); err == nil || !strings.Contains(err.Error(), "unknown") {
			t.Errorf("%s: %v", reply, err)
		}
	}
	cl, _ = answer(t, http.StatusGone, `{"error":"too late","too_late":true}`)
	if err := cl.UploadTable(context.Background(), "s1", 7, body); Refusal(err) != "too_late" {
		t.Errorf("410: %v", err)
	}
}

func TestAbandon(t *testing.T) {
	cl, a := answer(t, http.StatusOK, `{"missing":3}`)
	if n, err := cl.Abandon(context.Background(), "s1"); err != nil || n != (Abandoned{Missing: 3}) || a.asked[0] != "POST /v1/sessions/s1/abandon" {
		t.Fatalf("%+v %v %v", n, err, a.asked)
	}
	cl, _ = answer(t, http.StatusOK, `{"missing":3,"cooldown_until":"2027-01-04T12:30:00Z"}`)
	until := time.Date(2027, 1, 4, 12, 30, 0, 0, time.UTC)
	if n, err := cl.Abandon(context.Background(), "s1"); err != nil || n.Missing != 3 || !n.CooldownUntil.Equal(until) {
		t.Fatalf("with a cooldown: %+v %v", n, err)
	}
	for _, reply := range []string{`{}`, `{"missing":null}`, `{"missing":-1}`} {
		cl, _ := answer(t, http.StatusOK, reply)
		if _, err := cl.Abandon(context.Background(), "s1"); err == nil {
			t.Errorf("%s: no error", reply)
		}
	}
	cl, _ = answer(t, http.StatusOK, `{"missing":0}`)
	if n, err := cl.Abandon(context.Background(), "s1"); err != nil || n != (Abandoned{}) {
		t.Errorf("0 missing: %+v %v", n, err)
	}
}

func TestCooldownOf(t *testing.T) {
	until := time.Date(2027, 1, 4, 12, 30, 0, 0, time.UTC)
	for _, c := range []struct {
		status int
		body   string
		ok     bool
	}{
		{http.StatusTooManyRequests, `{"error":"x","cooldown":true,"cooldown_until":"2027-01-04T12:30:00Z"}`, true},
		{http.StatusTooManyRequests, `{"error":"too many requests"}`, false},
		{http.StatusTooManyRequests, `{"error":"x","cooldown":true}`, false},
		{http.StatusConflict, `{"error":"x","cooldown":true,"cooldown_until":"2027-01-04T12:30:00Z"}`, false},
	} {
		cl, _ := answer(t, c.status, c.body)
		_, err := cl.StartSession(context.Background(), strings.Repeat("a", 64), startKey)
		if got, ok := CooldownOf(err); ok != c.ok || (ok && !got.Equal(until)) {
			t.Errorf("%d %s: %s %v", c.status, c.body, got, ok)
		}
		// The same for a bot's rest, which is not the coach's cooldown.
		cl, _ = answer(t, c.status, strings.ReplaceAll(c.body, "cooldown", "resting"))
		_, err = cl.StartSession(context.Background(), strings.Repeat("a", 64), startKey)
		if got, ok := RestingOf(err); ok != c.ok || (ok && !got.Equal(until)) {
			t.Errorf("resting, %d %s: %s %v", c.status, c.body, got, ok)
		}
		if _, ok := CooldownOf(err); ok {
			t.Errorf("a rest read as a cooldown: %v", err)
		}
	}
}

func TestCurrentSession(t *testing.T) {
	s := issued(2)
	s.State = "open"
	s.Tables[0].Status, s.Tables[0].BodySHA256 = "returned", fp('9')
	s.Tables[1].Status = "issued"
	cl, a := answer(t, http.StatusOK, asJSON(t, s))
	got, ok, err := cl.CurrentSession(context.Background())
	if err != nil || !ok || got.ID != "s1" || got.Tables[0].Status != "returned" || a.asked[0] != "GET /v1/sessions/current" {
		t.Fatalf("%+v %v %v", got, ok, err)
	}
	cl, _ = answer(t, http.StatusNotFound, `{"error":"none","none_open":true}`)
	if _, ok, err := cl.CurrentSession(context.Background()); ok || err != nil {
		t.Fatalf("none open: %v %v", ok, err)
	}
	// All else is no word on whether one is open.
	closed, unknown := s, s
	closed.State, closed.Tables = "done", s.Tables[:1]
	unknown.State = ""
	for _, c := range []struct {
		name   string
		status int
		body   string
	}{
		{"an older server's 404", http.StatusNotFound, `{"error":"you have no league session open"}`},
		{"a proxy's 404", http.StatusNotFound, "<html>not found</html>"},
		{"another 404 of the server's", http.StatusNotFound, `{"error":"no","no_session":true}`},
		{"a failed server", http.StatusBadGateway, `{"none_open":true}`},
		{"a closed session", http.StatusOK, asJSON(t, closed)},
		{"an older server's session, with no state", http.StatusOK, asJSON(t, unknown)},
		{"not a whole session", http.StatusOK, `{"id":"s1","state":"open"}`},
	} {
		cl, _ := answer(t, c.status, c.body)
		if got, ok, err := cl.CurrentSession(context.Background()); ok || err == nil || got.ID != "" {
			t.Errorf("%s: %+v, %v, %v", c.name, got, ok, err)
		}
	}
}

// Only the server's own word is one: a session that hangs together, or a
// refusal with its mark. All else is an error that is neither.
func TestOwnSession(t *testing.T) {
	whole := func(change func(*Session)) string {
		s := issued(2)
		s.State = "abandoned"
		s.Tables[0].Status, s.Tables[0].BodySHA256 = "returned", fp('9')
		s.Tables[1].Status = "missing"
		change(&s)
		return asJSON(t, s)
	}
	unclear := errors.New("neither")
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"closed", http.StatusOK, whole(func(*Session) {}), nil},
		{"open", http.StatusOK, whole(func(s *Session) { s.State, s.Tables[1].Status = "open", "issued" }), nil},
		{"no such", http.StatusNotFound, `{"error":"no","no_session":true}`, ErrNoSession},
		{"another's", http.StatusForbidden, `{"error":"no","not_yours":true}`, ErrNotYours},
		{"a 404 with no mark", http.StatusNotFound, `{"error":"no such page"}`, unclear},
		{"a 404 of no JSON", http.StatusNotFound, "not found", unclear},
		{"a 403 with no mark", http.StatusForbidden, "{}", unclear},
		{"a failed server", http.StatusInternalServerError, `{"no_session":true}`, unclear},
		{"signed out", http.StatusUnauthorized, `{"error":"no","login":true}`, unclear},
		{"no state", http.StatusOK, whole(func(s *Session) { s.State = "" }), unclear},
		{"closed, a table to come", http.StatusOK, whole(func(s *Session) { s.Tables[1].Status = "issued" }), unclear},
		{"open, a table missing", http.StatusOK, whole(func(s *Session) { s.State = "open" }), unclear},
		{"done, a table missing", http.StatusOK, whole(func(s *Session) { s.State = "done" }), unclear},
		{"returned, by which upload?", http.StatusOK, whole(func(s *Session) { s.Tables[0].BodySHA256 = "" }), unclear},
		{"not a whole session", http.StatusOK, whole(func(s *Session) { s.Tables = nil }), unclear},
	} {
		cl, a := answer(t, c.status, c.body)
		got, err := cl.OwnSession(context.Background(), "s1")
		said := errors.Is(err, ErrNoSession) || errors.Is(err, ErrNotYours)
		if c.want == unclear && (err == nil || said) || c.want != unclear && !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
		if c.want == nil && (got.ID != "s1" || got.Tables[0].BodySHA256 != fp('9')) {
			t.Errorf("%s: %+v", c.name, got)
		}
		if a.asked[0] != "GET /v1/sessions/s1" {
			t.Errorf("asked %q", a.asked)
		}
	}
	cl, _ := answer(t, http.StatusOK, whole(func(*Session) {}))
	if _, err := cl.OwnSession(context.Background(), "s2"); !errors.Is(err, ErrBadSession) {
		t.Errorf("another session than the one asked for: %v", err)
	}
}

// A fault's text is cut to fit the server's limit as JSON, between two
// characters, as long as it can be; a text that fits goes whole.
func TestWireFault(t *testing.T) {
	for _, short := range []string{"", "bot ran out of fuel", strings.Repeat("x", limits.FaultBytes-2), strings.Repeat("<", (limits.FaultBytes-2)/6)} {
		if got := WireFault(short); got != short {
			t.Fatalf("%d bytes cut to %d", len(short), len(got))
		}
	}
	if got := WireFault("a\xffb"); got != "a\uFFFDb" {
		t.Fatalf("not UTF-8: %q", got)
	}
	pieces := []string{"a", "é", "€", "𝄞", "<", ">", "&", "\"", "\\", "\n", "\x01", "\u2028", "\xff", " "}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		var b strings.Builder
		for range rng.IntN(3000) {
			b.WriteString(pieces[rng.IntN(len(pieces))])
		}
		in := strings.ToValidUTF8(b.String(), "\uFFFD")
		got := WireFault(b.String())
		if !utf8.ValidString(got) || !strings.HasPrefix(in, got) || limits.FaultSize(got) > limits.FaultBytes {
			t.Fatalf("%d bytes (%d as JSON) from %q", len(got), limits.FaultSize(got), in)
		}
		if got != in {
			// The next character would not have fitted.
			r, _ := utf8.DecodeRuneInString(in[len(got):])
			if limits.FaultSize(got+string(r)) <= limits.FaultBytes {
				t.Fatalf("cut at %d bytes (%d as JSON), but %q fits", len(got), limits.FaultSize(got), r)
			}
		}
	}
}

func TestASessionsMemoryPeaks(t *testing.T) {
	for body, want := range map[string]int64{
		asJSON(t, issued(1)): 0, // none, as from a server older than the field
		strings.Replace(asJSON(t, issued(1)), `"memory_peaks":null`, `"memory_peaks":{"`+fp('b')+`":65536}`, 1): 65536,
	} {
		c, _ := answer(t, http.StatusCreated, strings.Replace(body, `"memory_peaks":null,`, "", 1))
		s, err := c.StartSession(context.Background(), fp('a'), startKey)
		if err != nil || s.MemoryPeaks[fp('b')] != want || s.MemoryPeaks[fp('c')] != 0 {
			t.Errorf("%v, %v; want %d", s.MemoryPeaks, err, want)
		}
	}
}
