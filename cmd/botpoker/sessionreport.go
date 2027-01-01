package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/fuel"
	"github.com/open-bot-poker-league/botpoker/internal/health"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/scores/tally"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// report writes the report of the session in file, issued as sess, into its
// folder, and prints it. Nothing else has the file open: then all of it is in
// session.sqlite, whose size the report names.
func (s *sessionRun) report(file string, sess client.Session, over bool) error {
	r, err := s.sessionReport(file, sess, over)
	if err != nil {
		return err
	}
	if err := report.Write(r); err != nil {
		return err
	}
	addViews(&r, filepath.Dir(file), false, s.stderr)
	s.result = &r
	if runLog, err := os.OpenFile(r.LogPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
		report.Summary(runLog, r)
		runLog.Close()
	}
	return report.Summary(s.log, r)
}

// tableStates are a table's states as a report has them, and what it says of
// one that doesn't count.
var tableStates = map[sessiondb.State]struct {
	state report.State
	why   string
}{
	sessiondb.Counted:  {report.Sent, ""},
	sessiondb.Finished: {report.NotSent, "it was not sent yet"},
	sessiondb.Other:    {report.OtherResult, "the league has another result for it"},
	sessiondb.Missing:  {report.Missing, "the session closed without it"},
	sessiondb.SetAside: {report.SetAside, "it can't be finished: "},
	sessiondb.ToPlay:   {report.Waiting, "still to play"},
}

// sessionReport is the report of a session, each finished table counted from its
// saved hands.
func (s *sessionRun) sessionReport(file string, sess client.Session, over bool) (report.Results, error) {
	run := state.RunIn(filepath.Dir(file))
	r := report.Results{Kind: state.League, StartedAt: s.started.UTC().Truncate(time.Second), Elapsed: time.Since(s.started).Seconds(),
		Server: s.c.Base(), Challenger: sess.Challenger, Defenders: sess.Defenders, Session: sess.ID, Over: over, Stopped: s.stopped,
		DBPath: file, ResultsPath: run.Results, LogPath: run.Log}
	if kept, err := s.kept(sess.Challenger); err == nil { // the report can do without
		r.Wasm, r.Data = kept.Wasm, kept.Data
	}
	db, err := sessiondb.Open(file)
	if err != nil {
		return r, err
	}
	defer db.Close()
	here, err := db.Here()
	if err != nil {
		return r, err
	}
	saved, err := db.Results()
	if err != nil {
		return r, err
	}
	at := states(here)
	bots := make([][]string, len(sess.Tables))
	for i, t := range sess.Tables {
		bots[i] = t.Seats
	}
	tables, err := tally.Tables(file, bots)
	if err != nil {
		return r, err
	}

	total := map[string]*tally.Sums{}
	by := map[string]*scores.Tables{} // each bot's, for its ±
	faults := map[string]string{}     // the first of each bot's
	broke := &health.Health{}
	var meter fuel.Meter
	for i, t := range sess.Tables {
		st, x := at[t.N], saved[t.N]
		if st.State == "" { // never prepared here, though a copy of this folder may have sent it
			switch {
			case t.Status == "returned":
				st.State = sessiondb.Other
			case over:
				st.State = sessiondb.Missing
			default:
				st.State = sessiondb.ToPlay
			}
		}
		// A receipt can be lost even though the league counted the result.
		// If the report's fresh read names it, prefer that word to the
		// earlier diagnostic without changing the saved session state.
		if s.uncertain[t.N] && st.State == sessiondb.Finished && t.Status == "returned" {
			st.State = sessiondb.Other
			if sameUpload(t, x.Upload) {
				st.State = sessiondb.Counted
			}
		}
		is := tableStates[st.State]
		if st.State == sessiondb.Missing && st.Why != "" { // it was set aside before
			is.why += ": "
		}
		rt := report.Table{Table: t.N, Bots: t.Seats, Seed: t.Seed, State: is.state, Uploaded: is.state == report.Sent, NotUploaded: is.why + st.Why}
		if why := s.why[t.N]; !over && why != "" && (!s.uncertain[t.N] || st.State == sessiondb.Finished) {
			rt.NotUploaded = why
		}
		if x.Upload == nil {
			tables[i] = &tally.Table{N: t.N, Bots: t.Seats}
			rt.Saved = x.Hands // resume goes on after these
			if left := t.Hands - x.Hands; is.state == report.Waiting && rt.NotUploaded == is.why && x.Hands > 0 && left > 0 {
				rt.NotUploaded = fmt.Sprintf("%d still to play", left)
			}
			if is.state == report.Sent || is.state == report.OtherResult {
				rt.NotScored = "its result isn't on this computer"
			}
			r.Tables = append(r.Tables, rt)
			continue
		}
		rt.Hands, rt.HandsPath = x.Hands, file
		r.Hands += x.Hands
		r.Tables = append(r.Tables, rt)
		var u client.TableUpload
		if err := json.Unmarshal(x.Upload, &u); err != nil || len(u.Seats) != len(t.Seats) {
			return r, fmt.Errorf("table %d's saved result can't be read: %v", t.N, err)
		}
		for c, fp := range t.Seats {
			if total[fp] == nil {
				total[fp], by[fp] = &tally.Sums{}, &scores.Tables{}
			}
			total[fp].Plus(tables[i].Seats[c])
			by[fp].Add(tables[i].Seats[c].N, tables[i].Seats[c].Sum)
			if faults[fp] == "" {
				faults[fp] = u.Seats[c].Fault
			}
		}
		var f play.Figures
		if err := json.Unmarshal(x.Figures, &f); err != nil {
			return r, fmt.Errorf("table %d's figures can't be read: %w", t.N, err)
		}
		if h := f.Health[0]; h != nil {
			first := ""
			if h.FirstFailed != nil {
				first = h.FirstFailed.Reason
			}
			broke.Add(t.N, h.Decisions, h.Errors, h.Illegal, first)
			for _, stop := range h.Stops {
				broke.Stop(stop.Table, stop.Kind, stop.Reason)
			}
		}
		if f.Fuel != nil {
			meter.Merge(f.Fuel)
		}
	}
	for i, b := range sess.Bots {
		seat := report.Seat{Label: b.Name, Version: b.Version, Fingerprint: b.Fingerprint, Fault: faults[b.Fingerprint]}
		if n := total[b.Fingerprint]; n != nil {
			seat.Hands, seat.Chips = n.N, n.Sum
			seat.BB100, seat.SE2 = scores.Result(n.N, float64(n.Sum), float64(n.Sq), *by[b.Fingerprint], session.BigBlind)
		}
		if i == 0 && r.Hands > 0 {
			seat.Health = broke
			if len(broke.Stops) > 0 { // in full, not as uploaded
				seat.Fault = broke.Stops[0].Reason
			}
		}
		r.Seats = append(r.Seats, seat)
	}
	r.Fuel = meter.Summary()
	r.Scores, err = tally.Scores(tables)
	return r, err
}
