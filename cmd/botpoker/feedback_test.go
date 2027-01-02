package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/credentials"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// feedbackRun is the run in testdata/feedback: a starter run's
// results.json, copied into a home of its own.
const feedbackRun = "20261220T021040Z-beginner"

// feedbackServer stands in for the server's POST /v1/feedback: it keeps
// each body it gets and answers status (201 with an id, else an error).
type feedbackServer struct {
	status int
	id     string // the answer's, as JSON has it
	mu     sync.Mutex
	bodies [][]byte
	auths  []string // each request's Authorization header
}

func (f *feedbackServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/feedback" {
		http.NotFound(w, r)
		return
	}
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.bodies = append(f.bodies, b)
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if f.status != http.StatusCreated {
		w.WriteHeader(f.status)
		w.Write([]byte(`{"error":"this address has sent 10 feedback messages in the last hour"}`))
		return
	}
	w.WriteHeader(http.StatusCreated)
	fmt.Fprintf(w, `{"id":"%s"}`, cmp.Or(f.id, "20261220T030000.000000000Z-00ff"))
}

func feedbackSetup(t *testing.T, status int) (*feedbackServer, string, testEnv) {
	t.Helper()
	f := &feedbackServer{status: status}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	home := filepath.Join(t.TempDir(), "home")
	run := filepath.Join(home, "runs", feedbackRun)
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "feedback", "runs", feedbackRun, "results.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Its paths are made this home's, as they must be absolute: on Windows, with a drive.
	const was = `"/home/coach/.botpoker/`
	if bytes.Count(raw, []byte(was)) != 3 {
		t.Fatalf("not 3 paths of %s in the run's results", was)
	}
	raw = bytes.ReplaceAll(raw, []byte(was), []byte(`"`+filepath.ToSlash(home)+`/`))
	if err := os.WriteFile(filepath.Join(run, "results.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return f, home, testEnv{state.HomeEnv: home, config.ServerEnv: srv.URL}
}

// The id is the server's text: printed without a terminal's codes.
func TestFeedbackEscapesTheID(t *testing.T) {
	t.Parallel()
	f, _, env := feedbackSetup(t, http.StatusCreated)
	f.id = `x\u001b[2J\u009b`
	if code, out, errw := env.botpoker("feedback", "slow"); code != exitOK || !strings.HasSuffix(out, `filed it as x\x1b[2J\u009b`+"\n") {
		t.Errorf("exit %d: %q %q", code, out, errw)
	}
	if code, out, _ := env.botpoker("feedback", "slow", "--json"); code != exitOK || !strings.Contains(out, `"x\u001b[2J\u009b"`) {
		t.Errorf("--json: exit %d: %q", code, out)
	}
}

// feedback sends the text with botpoker's version, the system and the
// coach signed in as, prints exactly the body the server got, then the
// id; --run attaches the run's scores and nothing else of it.
func TestFeedbackSendsWhatItPrints(t *testing.T) {
	t.Parallel()
	f, home, env := feedbackSetup(t, http.StatusCreated)
	tok := someToken(t)
	saveSignIn(t, home, env[config.ServerEnv], tok, "Ada")
	code, out, errw := env.botpoker("feedback", "the league table was \"slow\"\non my laptop", "--run", feedbackRun)
	if code != exitOK || len(f.bodies) != 1 {
		t.Fatalf("exit %d, %d bodies: %s%s", code, len(f.bodies), out, errw)
	}
	if f.auths[0] != "Bearer "+tok {
		t.Errorf("sent Authorization %q: the server files the account from the sign-in", f.auths[0])
	}
	body := f.bodies[0]
	want := "sending to " + env[config.ServerEnv] + ":\n" + string(body) + "\nsent; the server filed it as 20261220T030000.000000000Z-00ff\n"
	if out != want {
		t.Fatalf("printed:\n%s\nwant:\n%s", out, want)
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(body, &sent); err != nil {
		t.Fatal(err)
	}
	var results map[string]json.RawMessage
	raw, _ := os.ReadFile(filepath.Join(home, "runs", feedbackRun, "results.json"))
	if err := json.Unmarshal(raw, &results); err != nil {
		t.Fatal(err)
	}
	run, old, err := scores.FromSE(results["scores"]) // the run is from before 0.4.0
	if err != nil || !old || bytes.Contains(run, []byte(`"se"`)) {
		t.Fatalf("the run's scores: %v, %v: %s", old, err, run)
	}
	for k, v := range map[string]string{"text": `"the league table was \"slow\"\non my laptop"`, "sdk_version": `"` + sdk.Version + `"`,
		"os": `"` + runtime.GOOS + `"`, "arch": `"` + runtime.GOARCH + `"`, "coach": `"Ada"`, "run": string(run)} {
		if !jsonEqual(t, sent[k], []byte(v)) {
			t.Errorf("%s: sent %s, want %s", k, sent[k], v)
		}
	}
	if len(sent) != 6 {
		t.Errorf("sent %d fields: %s", len(sent), body)
	}
	for _, not := range []string{"session.sqlite", "run.log", "db_path", "mybot.wasm", results["challenger"].String()} {
		if bytes.Contains(body, []byte(strings.Trim(not, `"`))) {
			t.Errorf("sent %q, which is not the run's scores", not)
		}
	}
}

func jsonEqual(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return bytes.Equal(ja, jb)
}

// Not signed in, with no run and --json: the object names the message as
// sent and its id.
func TestFeedbackJSON(t *testing.T) {
	t.Parallel()
	f, _, env := feedbackSetup(t, http.StatusCreated)
	code, out, errw := env.botpoker("feedback", "--json", "hi")
	var got struct {
		Server string          `json:"server"`
		Sent   json.RawMessage `json:"sent"`
		ID     string          `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != exitOK || len(f.bodies) != 1 {
		t.Fatalf("exit %d, %v: %s%s", code, err, out, errw)
	}
	if !jsonEqual(t, got.Sent, f.bodies[0]) || got.ID == "" || got.Server != env[config.ServerEnv] || bytes.Contains(f.bodies[0], []byte("coach")) || bytes.Contains(f.bodies[0], []byte(`"run"`)) {
		t.Fatalf("printed %s; sent %s", out, f.bodies[0])
	}
	if f.auths[0] != "" {
		t.Fatalf("not signed in, sent Authorization %q", f.auths[0])
	}
}

// The optional identity lookup uses the same token selection as whoami.
func TestFeedbackSignInIsOptional(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                            string
		envToken, fileToken, unreadable bool
		meStatus                        int
		wantAuth, wantCoach             bool
	}{
		{name: "environment", envToken: true, meStatus: http.StatusOK, wantAuth: true, wantCoach: true},
		{name: "environment overrides file", envToken: true, fileToken: true, meStatus: http.StatusOK, wantAuth: true, wantCoach: true},
		{name: "rejected token", envToken: true, meStatus: http.StatusUnauthorized},
		{name: "identity unavailable", envToken: true, meStatus: http.StatusServiceUnavailable, wantAuth: true},
		{name: "malformed token", envToken: true, fileToken: true},
		{name: "unreadable file", unreadable: true},
		{name: "signed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			tok, fileTok := someToken(t), someToken(t)
			if tc.envToken && tc.meStatus == 0 {
				tok = "invalid-test-credential"
			}
			f := &feedbackServer{status: http.StatusCreated}
			lookups := make(chan bool, 2)
			mux := http.NewServeMux()
			mux.HandleFunc("GET /v1/me", func(w http.ResponseWriter, r *http.Request) {
				lookups <- r.Header.Get("Authorization") == "Bearer "+tok
				if tc.meStatus == http.StatusOK {
					fmt.Fprint(w, `{"coach":"Mara"}`)
				} else {
					// A failed optional lookup is neither printed nor copied into the message.
					w.WriteHeader(tc.meStatus)
					json.NewEncoder(w).Encode(map[string]string{"error": tok})
				}
			})
			mux.Handle("POST /v1/feedback", f)
			srv := httptest.NewServer(mux)
			defer srv.Close()
			env := testEnv{state.HomeEnv: home, config.ServerEnv: srv.URL}
			if tc.envToken {
				env[credentials.TokenEnv] = tok
			}
			if tc.fileToken {
				saveSignIn(t, home, srv.URL, fileTok, "Ada")
			}
			if tc.unreadable {
				// A directory in place of the file fails even for users that can bypass mode bits.
				if err := os.Mkdir(credentials.Path(home), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			code, out, errw := env.botpoker("feedback", "hi", "--json")
			if strings.Contains(out+errw, tok) || strings.Contains(out+errw, fileTok) {
				t.Fatal("printed a credential")
			}
			if code != exitOK || len(f.bodies) != 1 {
				t.Fatalf("exit %d, sent %d messages", code, len(f.bodies))
			}
			wantAuth := ""
			if tc.wantAuth {
				wantAuth = "Bearer " + tok
			}
			if f.auths[0] != wantAuth {
				t.Error("wrong Authorization on feedback")
			}
			var sent map[string]json.RawMessage
			if err := json.Unmarshal(f.bodies[0], &sent); err != nil {
				t.Fatal(err)
			}
			if tc.wantCoach && string(sent["coach"]) != `"Mara"` || !tc.wantCoach && sent["coach"] != nil {
				t.Error("wrong coach in feedback")
			}
			if tc.meStatus == 0 {
				if len(lookups) != 0 {
					t.Error("looked up an unavailable identity")
				}
			} else if len(lookups) != 1 || !<-lookups {
				t.Error("expected one identity lookup with the environment token")
			}
		})
	}
}

// Attribution must not consume space the sender could otherwise use.
func TestFeedbackDropsCoachAtBodyLimit(t *testing.T) {
	t.Parallel()
	empty, err := client.FeedbackBody(client.Feedback{SDKVersion: sdk.Version, OS: runtime.GOOS, Arch: runtime.GOARCH})
	if err != nil {
		t.Fatal(err)
	}
	// JSON encodes a control byte as six bytes; ASCII fills the remainder.
	room := limits.FeedbackBytes - len(empty)
	text := strings.Repeat("\x01", room/6) + strings.Repeat("x", room%6)
	if len(text)+1 > limits.FeedbackTextBytes {
		t.Fatal("test exceeds the text limit")
	}
	for _, source := range []string{"environment", "credentials file"} {
		t.Run(source, func(t *testing.T) {
			tok := someToken(t)
			f := &feedbackServer{status: http.StatusCreated}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /v1/me", func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+tok {
					t.Error("wrong identity lookup credential")
				}
				fmt.Fprint(w, `{"coach":"Mara"}`)
			})
			mux.Handle("POST /v1/feedback", f)
			srv := httptest.NewServer(mux)
			defer srv.Close()
			home := t.TempDir()
			env := testEnv{state.HomeEnv: home, config.ServerEnv: srv.URL}
			if source == "environment" {
				env[credentials.TokenEnv] = tok
			} else {
				saveSignIn(t, home, srv.URL, tok, "Mara")
			}

			code, _, _ := env.botpoker("feedback", text, "--json")
			f.mu.Lock()
			if code != exitOK || len(f.bodies) != 1 {
				t.Errorf("exact limit: exit %d, sent %d messages, want success and one message", code, len(f.bodies))
			} else {
				var sent map[string]json.RawMessage
				if err := json.Unmarshal(f.bodies[0], &sent); err != nil || len(f.bodies[0]) != limits.FeedbackBytes || sent["coach"] != nil || f.auths[0] != "Bearer "+tok {
					t.Errorf("exact limit: %d bytes, coach present %t, authorized %t, decode error %v", len(f.bodies[0]), sent["coach"] != nil, f.auths[0] == "Bearer "+tok, err)
				}
			}
			before := len(f.bodies)
			f.mu.Unlock()

			code, _, errw := env.botpoker("feedback", text+"x", "--json")
			f.mu.Lock()
			defer f.mu.Unlock()
			want := fmt.Sprintf("the message is %d bytes, over the limit of %d", limits.FeedbackBytes+1, limits.FeedbackBytes)
			if code != exitUsage || len(f.bodies) != before || !strings.Contains(errw, want) {
				t.Errorf("one byte over: exit %d, sent %d more messages, want size refusal and no new message", code, len(f.bodies)-before)
			}
		})
	}
}

// Usage mistakes send nothing and exit 2; the server's refusal, or no
// server, exits 3 with what it said.
func TestFeedbackRefusals(t *testing.T) {
	t.Parallel()
	f, home, env := feedbackSetup(t, http.StatusCreated)
	for _, c := range []struct {
		args []string
		says string
	}{
		{nil, "name the text to send"},
		{[]string{"  "}, "the text is empty"},
		{[]string{strings.Repeat("a", limits.FeedbackTextBytes+1)}, "over the limit of 4096"},
		{[]string{"hi", "--run", "nosuch"}, "no run nosuch"},
		{[]string{"hi", "--run", filepath.Join(home, "nosuch")}, "no run " + filepath.Join(home, "nosuch")},
		{[]string{"hi", "there"}, `one text, not also "there"`},
		{[]string{strings.Repeat("\x01", limits.FeedbackTextBytes)}, "the message is 24"}, // each one \u0001 in JSON
	} {
		code, out, errw := env.botpoker(append([]string{"feedback"}, c.args...)...)
		if code != exitUsage || out != "" || !strings.Contains(errw, c.says) {
			t.Errorf("feedback %q: exit %d, %q, %q", c.args, code, out, errw)
		}
	}
	if code, _, errw := env.botpoker("feedback", strings.Repeat("a", limits.FeedbackTextBytes)); code != exitOK {
		t.Errorf("text at its limit: exit %d: %s", code, errw)
	}
	if len(f.bodies) != 1 {
		t.Fatalf("%d sent, want 1 (the text at its limit)", len(f.bodies))
	}
	busy, _, busyEnv := feedbackSetup(t, http.StatusTooManyRequests)
	if code, _, errw := busyEnv.botpoker("feedback", "hi"); code != exitNetwork || !strings.Contains(errw, "429 Too Many Requests: this address has sent 10") || len(busy.bodies) != 1 {
		t.Errorf("refused: exit %d: %s", code, errw)
	}
	env[config.ServerEnv] = noServer
	if code, _, errw := env.botpoker("feedback", "hi"); code != exitNetwork || !strings.Contains(errw, "could not be reached") {
		t.Errorf("no server: exit %d: %s", code, errw)
	}
}

// The file a run's scores come from may be far bigger than a message (a
// run's results.json carries more than its scores), up to
// limits.ResultsBytes; what is sent is the scores, the same message as
// for the run as written. A file over that is refused before it is read,
// with nothing sent.
func TestFeedbackRunFileLimit(t *testing.T) {
	t.Parallel()
	f, home, env := feedbackSetup(t, http.StatusCreated)
	results := filepath.Join(home, "runs", feedbackRun, "results.json")
	if code, _, errw := env.botpoker("feedback", "hi", "--run", feedbackRun); code != exitOK {
		t.Fatalf("the run as written: exit %d: %s", code, errw)
	}
	raw, err := os.ReadFile(results)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	keys["more"], _ = json.Marshal(strings.Repeat("x", 10*limits.FeedbackBytes))
	padded, _ := json.Marshal(keys)
	if err := os.WriteFile(results, padded, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errw := env.botpoker("feedback", "hi", "--run", feedbackRun); code != exitOK || len(f.bodies) != 2 || !bytes.Equal(f.bodies[0], f.bodies[1]) {
		t.Fatalf("a %d-byte results.json: exit %d: %s\nsent %d: %s", len(padded), code, errw, len(f.bodies), f.bodies)
	}

	file, err := os.Create(results)
	if err == nil {
		err = file.Truncate(limits.ResultsBytes + 1)
		file.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	code, out, errw := env.botpoker("feedback", "hi", "--run", feedbackRun)
	want := fmt.Sprintf("botpoker feedback: %s is %d bytes, over the %d a run's results.json may be: not a run's results\n", results, limits.ResultsBytes+1, limits.ResultsBytes)
	if code != exitLocal || out != "" || errw != want || len(f.bodies) != 2 {
		t.Fatalf("a results.json over the limit: exit %d, %q, %q, %d sent", code, out, errw, len(f.bodies))
	}
}
