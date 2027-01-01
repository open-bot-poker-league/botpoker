// Package ranking is a leaderboard as the server sends it and botpoker reads it:
// which one it is (View), its rows, and a table's Finish Points.
package ranking

import (
	"fmt"
	"net/url"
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
}
