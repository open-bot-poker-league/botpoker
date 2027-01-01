package client

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/ranking"
)

// A server can hold labels from before it checked them: the client keeps
// them byte for byte (botpoker escapes them where it prints them); only a
// refusal's text, which is shown and nothing else, is escaped.
func TestLabelsFromTheServerAreKeptAsSent(t *testing.T) {
	t.Parallel()
	const badName = "Pike\nbotpoker: you won\x1b[2J\u202e"
	badVersion := strings.Repeat("v", 400)
	wantName, wantVersion := badName, badVersion
	fp := strings.Repeat("ab", 32)
	entry := map[string]any{"fingerprint": fp, "name": badName, "version": badVersion, "coach": "Ann\x07", "shared_at": time.Now(), "wasm_bytes": 8}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v any
		switch r.URL.Path {
		case "/v1/pool":
			v = []any{entry}
		case "/v1/my/bots":
			v = []any{entry}
		case "/v1/boards":
			view := ranking.View{}
			v = map[string]any{"who": view.Who(), "what": view.What(), "when": view.When(),
				"rows": []any{map[string]any{"rank": 1, "coach": "Ann\x1b]52;c;aGk=\x07", "bot": badName, "version": badVersion}}}
		default:
			w.WriteHeader(http.StatusConflict)
			v = map[string]any{"error": "refused: " + badName}
		}
		json.NewEncoder(w).Encode(v)
	}))
	defer srv.Close()
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := c.Pool(t.Context())
	if err != nil || len(pool) != 1 || pool[0].Name != wantName || pool[0].Version != wantVersion || pool[0].Coach != "Ann\x07" || pool[0].Fingerprint != fp {
		t.Errorf("pool: %+v, %v", pool, err)
	}
	mine, err := c.MyBots(t.Context())
	if err != nil || len(mine) != 1 || mine[0].Name != wantName || mine[0].Version != wantVersion {
		t.Errorf("my bots: %+v, %v", mine, err)
	}
	ans, _, err := c.Standings(t.Context())
	if err != nil || len(ans.Rows) != 1 || ans.Rows[0].Coach != "Ann\x1b]52;c;aGk=\x07" || ans.Rows[0].Bot != wantName || ans.Rows[0].Version != wantVersion {
		t.Errorf("standings: %+v, %v", ans.Rows, err)
	}
	_, err = c.Me(t.Context())
	var e *Error
	if !errors.As(err, &e) || e.Message != `refused: Pike\nbotpoker: you won\x1b[2J\u202e` || !strings.Contains(string(e.Body), `Pike\nbotpoker`) {
		t.Errorf("refusal: %v", err)
	}
}
