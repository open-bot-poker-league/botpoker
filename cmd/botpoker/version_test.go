package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/token"
	"github.com/open-bot-poker-league/botpoker/internal/version"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

func TestVersion(t *testing.T) {
	code, out, errw := botpoker("version")
	if code != exitOK || errw != "" || out != "botpoker "+sdk.Version+" ("+runtime.Version()+", "+runtime.GOOS+"/"+runtime.GOARCH+")\n" {
		t.Fatalf("%d %q %q", code, out, errw)
	}
	code, out, _ = botpoker("version", "--server=not a URL", "--json")
	var got map[string]string
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != exitOK || got["version"] != sdk.Version || got["go"] != runtime.Version() || got["os"] != runtime.GOOS || got["arch"] != runtime.GOARCH {
		t.Fatalf("%d %q %v", code, out, err)
	}
	if code, _, errw := botpoker("version", "extra"); code != exitUsage || !strings.Contains(errw, "takes no arguments") {
		t.Fatalf("%d %q", code, errw)
	}
}

// versionServer is a server that answers whoami as Ada, and refuses a
// publish with 426, each answer naming current and minimum (none if "").
func versionServer(t *testing.T, current, minimum string) testEnv {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if current != "" {
			w.Header().Set(version.HeaderCurrent, current)
			w.Header().Set(version.HeaderMinimum, minimum)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/me":
			w.Write([]byte(`{"coach":"Ada","account":"acct-ada","active_bots":1,"max_active_bots":10}`))
		case "/v1/pool", "/v1/my/bots":
			w.Write([]byte(`[]`))
		case "/v1/bots":
			w.WriteHeader(http.StatusUpgradeRequired)
			w.Write([]byte(`{"error":"botpoker ` + sdk.Version + ` is older than ` + minimum + `, the oldest botpoker this server takes publishes and results from; to update, ..."}`))
		case "/v1/sessions/current":
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"none_open":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	home := filepath.Join(t.TempDir(), "home")
	tok, err := token.New()
	if err != nil {
		t.Fatal(err)
	}
	saveSignIn(t, home, srv.URL, tok, "Ada")
	return testEnv{state.HomeEnv: home, config.ServerEnv: srv.URL}
}

// Behind the server's current botpoker, a command that asks the server
// says so in one line on stderr after its own output, and only then.
func TestACommandSaysWhenBotpokerIsOutOfDate(t *testing.T) {
	env := versionServer(t, "9.0.0", "0.0.1")
	code, out, errw := env.botpoker("whoami")
	want := "botpoker " + sdk.Version + " is out of date; 9.0.0 is current. To update, get the SDK again from " +
		"https://github.com/open-bot-poker-league/botpoker and build botpoker again, as docs/SDK.md says under Updating.\n"
	if code != exitOK || !strings.Contains(out, "coach    Ada") || errw != want {
		t.Fatalf("%d\n%s\n%q", code, out, errw)
	}
	for _, current := range []string{sdk.Version, "0.0.1", "junk", ""} {
		env := versionServer(t, current, "0.0.1")
		if code, out, errw := env.botpoker("whoami"); code != exitOK || errw != "" {
			t.Errorf("current %q: %d\n%s\n%q", current, code, out, errw)
		}
	}
	// A command that asks no server says nothing.
	if code, _, errw := env.botpoker("version"); code != exitOK || errw != "" {
		t.Fatalf("version: %d %q", code, errw)
	}
}

// With --json the update goes in the object, as botpoker_update, and not
// on stderr.
func TestJSONCarriesTheUpdate(t *testing.T) {
	env := versionServer(t, "9.0.0", "0.0.1")
	code, out, errw := env.botpoker("whoami", "--json")
	var got struct {
		Update *version.Update `json:"botpoker_update"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != exitOK || errw != "" || got.Update == nil ||
		got.Update.Version != sdk.Version || got.Update.Current != "9.0.0" || got.Update.Minimum != "0.0.1" || !strings.Contains(got.Update.Steps, config.Repo) {
		t.Fatalf("%d %q %q %v", code, out, errw, err)
	}
	env = versionServer(t, sdk.Version, sdk.Version)
	if code, out, _ := env.botpoker("whoami", "--json"); code != exitOK || strings.Contains(out, "botpoker_update") {
		t.Fatalf("up to date: %d %q", code, out)
	}
}

// Below the minimum, the server refuses a publish (426): botpoker exits 3
// with the server's words, and says how to update.
func TestAPublishRefusedAsTooOld(t *testing.T) {
	t.Parallel()
	env := versionServer(t, "9.0.0", "9.0.0")
	code, _, errw := env.botpoker("publish", bots(t)["six"], "--name", "Six", "--version", "1.0.0")
	if code != exitNetwork || !strings.Contains(errw, "is older than 9.0.0") || !strings.HasSuffix(errw, "as docs/SDK.md says under Updating.\n") {
		t.Fatalf("%d\n%s", code, errw)
	}
}

// Below the server's minimum, league stops before it asks for a session:
// the server would refuse the session's tables. At or above it, league
// goes on (here to the next check, an unpublished bot).
func TestLeagueBelowTheMinimumPlaysNothing(t *testing.T) {
	env := versionServer(t, "9.0.0", "9.0.0")
	code, out, errw := env.botpoker("league", bots(t)["six"])
	runs, _ := os.ReadDir(filepath.Join(env[state.HomeEnv], "runs"))
	if code != exitNetwork || !strings.Contains(errw, "botpoker "+sdk.Version+" is older than 9.0.0") || strings.Contains(errw+out, "couldn't be asked") || len(runs) != 0 {
		t.Fatalf("%d %d runs\n%s\n%s", code, len(runs), out, errw)
	}
	code, out, _ = env.botpoker("league", bots(t)["six"], "--json")
	var got struct {
		Error  string          `json:"error"`
		Update *version.Update `json:"botpoker_update"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != exitNetwork || !strings.Contains(got.Error, "older than 9.0.0") || got.Update == nil || got.Update.Minimum != "9.0.0" {
		t.Fatalf("--json: %d %q %v", code, out, err)
	}
	env = versionServer(t, "9.0.0", sdk.Version)
	if code, _, errw := env.botpoker("league", bots(t)["six"]); code != exitUsage || !strings.Contains(errw, "is not published") {
		t.Fatalf("at the minimum: %d %s", code, errw)
	}
}
