package client

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStandingsRejectsMalformedAnswer(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{}`, `{"who":"coach","what":"bb100","when":"25-sessions","rows":null}`,
		`{"who":"bot","what":"bb100","when":"25-sessions","rows":[]}`,
		`{"who":"coach","what":"bb100","when":"25-sessions","rows":[]} {}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, raw) }))
		c, err := New(srv.URL)
		if err != nil {
			srv.Close()
			t.Fatal(err)
		}
		_, body, err := c.Standings(t.Context())
		srv.Close()
		if err == nil || body != nil {
			t.Errorf("invalid reply accepted: %s", raw)
		}
	}
}
