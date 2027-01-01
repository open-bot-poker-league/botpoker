package ranking

import "github.com/open-bot-poker-league/botpoker/internal/scores"

// Row is one coach or bot on a leaderboard.
type Row struct {
	Rank         int      `json:"rank"`
	CoachID      string   `json:"-"`
	Coach        string   `json:"coach"`
	Bot          string   `json:"bot,omitempty"`
	Version      string   `json:"version,omitempty"`
	Fingerprint  string   `json:"fingerprint,omitempty"`
	BB100        float64  `json:"bb100"`
	SE2          *float64 `json:"se2"`
	FinishPoints float64  `json:"finish_points"`
	Hands        int64    `json:"hands"`
	Sessions     int      `json:"sessions"`
	// Tables are the tables issued with the bot (or the coach's bots) as
	// challenger, and Missing those of them that went missing: given up
	// or expired, not uploaded.
	Tables  int `json:"tables"`
	Missing int `json:"missing"`
}

// PlusMinus is r's ± as it is shown, "" if it has none.
func (r Row) PlusMinus() string {
	if r.SE2 == nil {
		return ""
	}
	return scores.PlusMinus(*r.SE2)
}
