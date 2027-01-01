// Package ranking is a leaderboard as the server sends it and botpoker reads it:
// which one it is (View), its rows, and a table's Finish Points.
package ranking

import (
	"fmt"
	"net/url"
	"time"
)

// View selects an entity, sort and window. Its zero value is the default.
type View struct{ Bots, Finish, Weekly bool }

// ParseView defaults omitted axes and rejects ambiguous or invalid axes.
func ParseView(q url.Values) (View, error) {
	var v View
	for _, a := range []struct {
		key, off, on string
		dest         *bool
	}{{"who", "coach", "bot", &v.Bots}, {"what", "bb100", "finish", &v.Finish}, {"when", "25-sessions", "7-days", &v.Weekly}} {
		values, present := q[a.key]
		if !present {
			continue
		}
		if len(values) != 1 || (values[0] != a.off && values[0] != a.on) {
			return View{}, fmt.Errorf("%s must be %s or %s", a.key, a.off, a.on)
		}
		*a.dest = values[0] == a.on
	}
	return v, nil
}

func (v View) Who() string {
	if v.Bots {
		return "bot"
	}
	return "coach"
}
func (v View) What() string {
	if v.Finish {
		return "finish"
	}
	return "bb100"
}
func (v View) When() string {
	if v.Weekly {
		return "7-days"
	}
	return "25-sessions"
}

func (v View) Query() string {
	return url.Values{"who": {v.Who()}, "what": {v.What()}, "when": {v.When()}}.Encode()
}

// Answer is GET /v1/boards's body.
type Answer struct {
	Who  string `json:"who"`
	What string `json:"what"`
	When string `json:"when"`
	Rows []Row  `json:"rows"`
	// OldFrom is when the scores were read, if the server can't update them
	// now. It is left out if they are current.
	OldFrom time.Time `json:"old_from,omitzero"`
}

// OldScores is what is said with scores that were read at from and can't be
// updated now, "" for the zero time: they are current. The time has its date if
// that isn't now's.
func OldScores(from, now time.Time) string {
	if from.IsZero() {
		return ""
	}
	from, now = from.UTC(), now.UTC()
	at := from.Format("15:04 UTC")
	if from.Format(time.DateOnly) != now.Format(time.DateOnly) {
		at = from.Format("15:04 UTC on Jan 2, 2006")
	}
	return "The leaderboards can't be updated right now. These are from " + at + "."
}
