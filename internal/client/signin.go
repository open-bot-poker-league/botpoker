package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
)

// Login is a sign-in the server has started: the code a person approves
// in the browser, the link that carries it, and when the code stops
// working.
type Login struct {
	Code      string    `json:"code"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// codeShape is a sign-in code as the server shows it: ABCD-EFGH.
var codeShape = regexp.MustCompile(`^[A-Z0-9]{4}-[A-Z0-9]{4}$`)

// TokenLabel is how the server lists a token made here: the program and
// the system it runs on, never the computer's name.
var TokenLabel = "botpoker on " + runtime.GOOS + "/" + runtime.GOARCH

// StartLogin asks the server for a sign-in code for the token whose hash
// is tokenHash. The token itself is never sent.
func (c *Client) StartLogin(ctx context.Context, tokenHash string) (Login, error) {
	const op = "POST /v1/login"
	body, err := json.Marshal(map[string]string{"token_hash": tokenHash, "label": TokenLabel})
	if err != nil {
		return Login{}, err
	}
	resp, err := c.do(ctx, op, http.MethodPost, "/v1/login", "application/json", bytes.NewReader(body))
	if err != nil {
		return Login{}, err
	}
	defer resp.Body.Close()
	var l Login
	if err := decode(op, resp.Body, maxReply, &l); err != nil {
		return Login{}, err
	}
	if !codeShape.MatchString(l.Code) {
		return Login{}, fmt.Errorf("%s: the server's code %q is not of the form ABCD-EFGH", op, l.Code)
	}
	if err := CheckLoginLink(l.URL); err != nil {
		return Login{}, fmt.Errorf("%s: %w", op, err)
	}
	if l.ExpiresAt.IsZero() {
		return Login{}, fmt.Errorf("%s: the server's answer says no expiry for the code", op)
	}
	return l, nil
}

// CheckLoginLink also applies to a link saved during an earlier run.
func CheckLoginLink(link string) error {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("the server's link %q is not an http:// or https:// address", link)
	}
	return config.CheckHTTP(u)
}

// The states of a sign-in, as the server answers a poll.
const (
	LoginPending = "pending" // the link has not been used yet
	LoginDone    = "done"    // signed in: the token works
	LoginExpired = "expired" // the code ran out before it was used
)

// LoginStatus is a poll's answer: the sign-in's state, and the coach
// name once it is done.
type LoginStatus struct {
	Status string `json:"status"`
	Coach  string `json:"coach,omitempty"`
}

// PollLogin asks how the sign-in with code is going, showing token: only
// the computer holding the token may ask. The server answers 404 for a
// code it doesn't know or a token that isn't the code's.
func (c *Client) PollLogin(ctx context.Context, code, token string) (LoginStatus, error) {
	op := "GET /v1/login/" + code
	resp, err := c.WithToken(token).do(ctx, op, http.MethodGet, "/v1/login/"+url.PathEscape(code), "", nil)
	if err != nil {
		return LoginStatus{}, err
	}
	defer resp.Body.Close()
	var s LoginStatus
	if err := decode(op, resp.Body, maxReply, &s); err != nil {
		return LoginStatus{}, err
	}
	switch {
	case s.Status == LoginDone && s.Coach == "":
		return LoginStatus{}, fmt.Errorf("%s: the server says done but names no coach", op)
	case s.Status != LoginPending && s.Status != LoginDone && s.Status != LoginExpired:
		return LoginStatus{}, fmt.Errorf("%s: the server answered status %q", op, s.Status)
	}
	return s, nil
}

// Me is the signed-in account, as the server sees it.
type Me struct {
	Account       string `json:"account"` // its id, which stays when the coach is renamed; "" from an older server
	Coach         string `json:"coach"`
	ActiveBots    int    `json:"active_bots"`
	MaxActiveBots int    `json:"max_active_bots"`
}

// Me asks the server who the token belongs to.
func (c *Client) Me(ctx context.Context) (Me, error) {
	const op = "GET /v1/me"
	resp, err := c.do(ctx, op, http.MethodGet, "/v1/me", "", nil)
	if err != nil {
		return Me{}, err
	}
	defer resp.Body.Close()
	var m Me
	if err := decode(op, resp.Body, maxReply, &m); err != nil {
		return Me{}, err
	}
	if m.Coach == "" {
		return Me{}, fmt.Errorf("%s: the server's answer names no coach", op)
	}
	return m, nil
}

// MyBot is one of the signed-in coach's published bots.
type MyBot struct {
	Fingerprint string    `json:"fingerprint"`
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	PublishedAt time.Time `json:"shared_at"`
	Active      bool      `json:"active"`
}

// MyBots is every bot the signed-in coach has published.
func (c *Client) MyBots(ctx context.Context) ([]MyBot, error) {
	const op = "GET /v1/my/bots"
	resp, err := c.do(ctx, op, http.MethodGet, "/v1/my/bots", "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var bots []MyBot
	if err := decode(op, resp.Body, maxListing, &bots); err != nil {
		return nil, err
	}
	for _, b := range bots {
		if !fingerprint.Valid(b.Fingerprint) {
			return nil, fmt.Errorf("%s: a bot's fingerprint %q is not 64 lowercase hex digits", op, b.Fingerprint)
		}
	}
	return bots, nil
}

// ErrBadRetireReceipt is wrapped by Retire's error when the server
// answered a retire with success but its answer can't be read as that
// bot, retired: the bot may or may not be out of the pool.
var ErrBadRetireReceipt = errors.New("the server's answer to the retire is not the bot, retired")

// Retired is the server's answer to a retire: the bot, no longer in the
// pool, and how many bots the coach has in the pool now.
type Retired struct {
	Fingerprint   string `json:"fingerprint"`
	ActiveBots    int    `json:"active_bots"`
	MaxActiveBots int    `json:"max_active_bots"`
}

// Retire asks the server to take the signed-in coach's bot with
// fingerprint fp, a whole one, out of the pool. It cannot be undone. The
// server answers a bot that is retired already the same way, so asking
// again after a lost answer is safe; a fingerprint that is not one of
// the coach's bots is an *Error with status 404.
func (c *Client) Retire(ctx context.Context, fp string) (Retired, error) {
	if !fingerprint.Valid(fp) {
		return Retired{}, fmt.Errorf("retire: %q is not a whole fingerprint, 64 lowercase hex digits", fp)
	}
	path := "/v1/my/bots/" + fp + "/retire"
	op := "POST " + path
	resp, err := c.do(ctx, op, http.MethodPost, path, "", nil)
	if err != nil {
		return Retired{}, err
	}
	defer resp.Body.Close()
	// Pointers tell a field the answer leaves out, or gives as null, from
	// false and from 0: 0 bots in the pool is a count, no count is not.
	var got struct {
		Fingerprint   string `json:"fingerprint"`
		Active        *bool  `json:"active"`
		ActiveBots    *int   `json:"active_bots"`
		MaxActiveBots int    `json:"max_active_bots"`
	}
	if err := decode(op, resp.Body, maxReply, &got); err != nil {
		if errors.Is(err, ErrUnreachable) {
			return Retired{}, err
		}
		return Retired{}, fmt.Errorf("%w: %v", ErrBadRetireReceipt, err)
	}
	switch {
	case got.Fingerprint != fp:
		return Retired{}, fmt.Errorf("%w: %s: it names fingerprint %q, not %s", ErrBadRetireReceipt, op, got.Fingerprint, fp)
	case got.Active == nil || *got.Active:
		return Retired{}, fmt.Errorf("%w: %s: it does not say the bot is out of the pool", ErrBadRetireReceipt, op)
	case got.ActiveBots == nil:
		return Retired{}, fmt.Errorf("%w: %s: it does not say how many bots are in the pool", ErrBadRetireReceipt, op)
	case got.MaxActiveBots <= 0 || *got.ActiveBots < 0 || *got.ActiveBots > got.MaxActiveBots:
		return Retired{}, fmt.Errorf("%w: %s: it counts %d of %d bots in the pool", ErrBadRetireReceipt, op, *got.ActiveBots, got.MaxActiveBots)
	}
	return Retired{Fingerprint: got.Fingerprint, ActiveBots: *got.ActiveBots, MaxActiveBots: got.MaxActiveBots}, nil
}

// Logout asks the server to stop taking the token this client signs in
// with.
func (c *Client) Logout(ctx context.Context) error {
	const op = "DELETE /v1/tokens/current"
	resp, err := c.do(ctx, op, http.MethodDelete, "/v1/tokens/current", "", nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
