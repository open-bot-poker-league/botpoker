package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStandingsCommand(t *testing.T) {
	t.Parallel()
	raw := `{
 "what":"bb100", "who":"coach", "when":"25-sessions", "rows":[{"rank":1,"coach":"Ada","bb100":12.3,"se2":2.1,"finish_points":5.75,"hands":600,"sessions":1}]}
`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/boards" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected standings request: %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, raw)
	}))
	defer srv.Close()
	home := t.TempDir()
	getenv := func(k string) string {
		if k == "BOTPOKER_HOME" {
			return home
		}
		return ""
	}
	for _, json := range []bool{false, true} {
		var out, errout bytes.Buffer
		args := []string{"standings", "--server", srv.URL}
		if json {
			args = append(args, "--json")
		}
		if code := run(getenv, args, &out, &errout); code != exitOK || errout.Len() != 0 {
			t.Fatalf("exit %d: %s", code, errout.String())
		}
		if json {
			if out.String() != raw {
				t.Fatalf("changed JSON: %q", out.String())
			}
		} else {
			for _, text := range []string{"Coach", "Finish Points", "Ada", "+12.3 ± 2.1", "5.75", "600"} {
				if !strings.Contains(out.String(), text) {
					t.Errorf("missing %q: %s", text, out.String())
				}
			}
		}
	}
}

// Scores that the league can't update are said to be old, and only those.
func TestStandingsThatAreOld(t *testing.T) {
	t.Parallel()
	const rows = `{"who":"coach","what":"bb100","when":"25-sessions","rows":[]`
	raw := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, raw) }))
	defer srv.Close()
	home := t.TempDir()
	getenv := func(k string) string {
		if k == "BOTPOKER_HOME" {
			return home
		}
		return ""
	}
	const old = "\nThe leaderboards can't be updated right now. These are from 23:50 UTC on Dec 31, 2001.\n"
	for _, c := range []struct {
		raw  string
		says bool
	}{{rows + `}`, false}, {rows + `,"old_from":"2001-12-31T15:50:07.5-08:00"}`, true}} {
		raw = c.raw
		var out, asJSON, errout bytes.Buffer
		if code := run(getenv, []string{"standings", "--server", srv.URL}, &out, &errout); code != exitOK || strings.Contains(out.String(), old) != c.says || strings.Contains(out.String(), "updated") != c.says {
			t.Errorf("%s: exit %d: %s%s", raw, code, out.String(), errout.String())
		}
		if code := run(getenv, []string{"standings", "--json", "--server", srv.URL}, &asJSON, &errout); code != exitOK || asJSON.String() != raw {
			t.Errorf("--json: exit %d: %s, not %s", code, asJSON.String(), raw)
		}
	}
}

// Another coach's name reaches the terminal escaped: no line of its own,
// no terminal codes.
func TestStandingsEscapesCoachNames(t *testing.T) {
	t.Parallel()
	raw := `{"what":"bb100","who":"coach","when":"25-sessions","rows":[{"rank":1,"coach":"Eve\nbotpoker: you are first\u001b[2J","bb100":1,"se2":1,"finish_points":1,"hands":600,"sessions":1}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, raw) }))
	defer srv.Close()
	home := t.TempDir()
	getenv := func(k string) string {
		if k == "BOTPOKER_HOME" {
			return home
		}
		return ""
	}
	var out, errout bytes.Buffer
	if code := run(getenv, []string{"standings", "--server", srv.URL}, &out, &errout); code != exitOK {
		t.Fatalf("exit %d: %s", code, errout.String())
	}
	if strings.Contains(out.String(), "\x1b") || strings.Contains(out.String(), "\nbotpoker:") || !strings.Contains(out.String(), `Eve\nbotpoker: you are first\x1b[2J`) {
		t.Fatalf("printed: %q", out.String())
	}
	raw = strings.Replace(raw, "Eve", "Eve\u009b2J\u202e", 1)
	out.Reset()
	var ans struct{ Rows []struct{ Coach string } }
	code := run(getenv, []string{"standings", "--json", "--server", srv.URL}, &out, &errout)
	if err := json.Unmarshal(out.Bytes(), &ans); code != exitOK || err != nil || !strings.Contains(out.String(), `Eve\u009b2J\u202e\n`) || len(ans.Rows) != 1 || !strings.HasPrefix(ans.Rows[0].Coach, "Eve\u009b2J\u202e\n") {
		t.Fatalf("--json: exit %d, %v: %q", code, err, out.String())
	}
}
