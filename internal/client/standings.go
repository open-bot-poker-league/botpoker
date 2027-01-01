package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/open-bot-poker-league/botpoker/internal/ranking"
)

// Standings reads the public default leaderboard. It preserves the
// server's JSON bytes for callers that want the wire response as-is.
func (c *Client) Standings(ctx context.Context) (ranking.Answer, json.RawMessage, error) {
	const path = "/v1/boards"
	const op = "GET " + path
	resp, err := c.do(ctx, op, http.MethodGet, path, "", nil)
	if err != nil {
		return ranking.Answer{}, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxListing+1))
	if err != nil {
		return ranking.Answer{}, nil, fmt.Errorf("%s: %w: %v", op, ErrUnreachable, err)
	}
	if len(raw) > maxListing {
		return ranking.Answer{}, nil, fmt.Errorf("%s: the reply is over %d bytes", op, maxListing)
	}
	var ans ranking.Answer
	if err := json.Unmarshal(raw, &ans); err != nil {
		return ranking.Answer{}, nil, fmt.Errorf("%s: invalid standings: %w", op, err)
	}
	v := ranking.View{}
	if ans.Who != v.Who() || ans.What != v.What() || ans.When != v.When() || ans.Rows == nil {
		return ranking.Answer{}, nil, fmt.Errorf("%s: the reply is not the default coach standings", op)
	}
	return ans, raw, nil
}
