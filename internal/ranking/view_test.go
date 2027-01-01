package ranking

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestOldScores(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 31, 23, 50, 0, 0, time.UTC)
	const says = "The leaderboards can't be updated right now. These are from "
	for _, c := range []struct {
		from, now time.Time
		want      string
	}{
		{time.Time{}, at, ""},
		{at.In(time.FixedZone("", -8*3600)), at.Add(9 * time.Minute), says + "23:50 UTC."},
		{at, at.Add(20 * time.Minute), says + "23:50 UTC on Dec 31, 2026."},
	} {
		if got := OldScores(c.from, c.now); got != c.want {
			t.Errorf("%v at %v: %q, want %q", c.from, c.now, got, c.want)
		}
	}
}

// Current scores have no old_from, so its presence alone says they are old.
func TestAnswerOldFrom(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 31, 23, 50, 0, 0, time.UTC)
	for _, from := range []time.Time{{}, at} {
		b, err := json.Marshal(Answer{OldFrom: from})
		if err != nil {
			t.Fatal(err)
		}
		var back Answer
		if err := json.Unmarshal(b, &back); err != nil || !back.OldFrom.Equal(from) || strings.Contains(string(b), "old_from") == from.IsZero() {
			t.Errorf("%v: %s, %v", from, b, err)
		}
	}
}
