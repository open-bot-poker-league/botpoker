// Package version compares botpoker versions and carries what a server
// says of them: the version it calls current, and the oldest it takes
// uploads from. Versions are semver's major.minor.patch, three numbers.
package version

import (
	"strconv"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/config"
)

// The headers on every /v1 answer: the botpoker version the server calls
// current, and the oldest it takes publishes and league tables from.
const (
	HeaderCurrent = "Botpoker-Current"
	HeaderMinimum = "Botpoker-Minimum"
)

// V is a version: major, minor, patch.
type V [3]int

// Parse reads "1.2.3" (three numbers of at most six digits, no sign,
// prefix, suffix or leading zero, as semver has them), or says it isn't
// one.
func Parse(s string) (V, bool) {
	var v V
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		if p == "" || len(p) > 6 || strings.TrimLeft(p, "0123456789") != "" || len(p) > 1 && p[0] == '0' {
			return v, false
		}
		v[i], _ = strconv.Atoi(p)
	}
	return v, true
}

// Less says whether a is older than b.
func Less(a, b V) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// Older says whether version a is older than b, both as Parse reads them;
// false if either isn't a version.
func Older(a, b string) bool {
	va, ok := Parse(a)
	vb, ok2 := Parse(b)
	return ok && ok2 && Less(va, vb)
}

// Update is what a coach is told when their botpoker is behind the
// server's: its version, the server's current one, the oldest the server
// takes uploads from ("" if not said), and how to update.
type Update struct {
	Version string `json:"version"`
	Current string `json:"current"`
	Minimum string `json:"minimum,omitempty"`
	Steps   string `json:"steps"`
}

// Steps is how to update: botpoker is built from the SDK, so updating is
// getting it again and building botpoker again.
const Steps = "get the SDK again from " + config.Repo + " and build botpoker again, as docs/SDK.md says under Updating"
