package search

import "github.com/open-bot-poker-league/botpoker/sdk"

// PerchStyleRollout is an editable, stateless example, not full Perch.
// Check for free; call a small bet with a pocket pair or a postflop pair
// involving a hole card. Fold the other hands when it costs chips to stay.
func PerchStyleRollout(s sdk.State) sdk.Action {
	if s.Legal.Check {
		return s.CheckOrCall()
	}
	paired := s.Hole[0].Rank() == s.Hole[1].Rank()
	for _, c := range s.Board {
		paired = paired || c.Rank() == s.Hole[0].Rank() || c.Rank() == s.Hole[1].Rank()
	}
	if paired && s.Legal.Call <= s.Pot/3 {
		return s.CheckOrCall()
	}
	return s.CheckOrFold()
}
