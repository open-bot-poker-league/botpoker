package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/version"
)

// Session is a league run the server issued: its challenger, the five
// defenders that sit at every one of its tables, and the tables.
type Session struct {
	ID string `json:"id"`
	// State is "open", or how the session closed: "done" (every table
	// returned), "abandoned" or "expired".
	State      string    `json:"state,omitempty"`
	ClosedAt   time.Time `json:"closed_at,omitzero"`
	Challenger string    `json:"challenger"`
	Defenders  []string  `json:"defenders"`
	// Bots are the six, the challenger and then the defenders in their
	// order: what it takes to download and name one, retired since or not.
	Bots      []SessionBot `json:"bots"`
	ExpiresAt time.Time    `json:"expires_at"`
	// MemoryPeaks is the MemoryPeak of each of the six bots, by fingerprint,
	// as it was when the session was issued: the same for as long as the
	// session is played. A bot that isn't in it wasn't measured.
	MemoryPeaks map[string]int64 `json:"memory_peaks"`
	Tables      []Ticket         `json:"tables"`
}

// Ticket is s as it was issued, without how it stands now: the same from
// every answer about the session.
func (s Session) Ticket() Session {
	s.State, s.ClosedAt, s.Tables = "", time.Time{}, slices.Clone(s.Tables)
	for i := range s.Tables {
		s.Tables[i].Status, s.Tables[i].BodySHA256 = "", ""
	}
	return s
}

// SessionBot is one of a session's bots, as published.
type SessionBot struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	WasmBytes   int64  `json:"wasm_bytes"`
	DataBytes   int64  `json:"data_bytes"`
}

// Ticket is one table of a session: its number, its deal's seed, its
// length and its seats' fingerprints in chair order, the challenger in
// chair 0.
type Ticket struct {
	N      int      `json:"n"`
	Seed   uint64   `json:"seed,string"` // a string: JSON numbers lose bits past 2^53
	Hands  int      `json:"hands"`
	Seats  []string `json:"seats"`
	Status string   `json:"status,omitempty"` // "issued", "returned" or "missing"; "" in a session just started
	// BodySHA256 is the sha256, in hex, of the upload that counted, for a
	// table returned: the coach's own if it is that of the bytes they sent.
	BodySHA256 string `json:"body_sha256,omitempty"`
}

// OpenSession is the coach's session that is still open, as the server
// names it when it refuses another.
type OpenSession struct {
	ID         string    `json:"id"`
	Challenger string    `json:"challenger"`
	Name       string    `json:"name"`
	Version    string    `json:"version"`
	TablesOpen int       `json:"tables_open"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// ErrBadSession wraps every error for a session the server sent that is
// not one: a ticket with no seed, seats that are not the session's six,
// tables not numbered 1 to n.
var ErrBadSession = errors.New("the server's session is not a usable one")

// The largest session this botpoker plays: the league's own. They are
// variables for tests, which play longer tables.
var MostTables, MostHands = limits.SessionTables, limits.SessionHands

// StartSession asks the server for a league session for the challenger,
// the fingerprint of one of the signed-in coach's published bots, and
// checks the session it gets is whole. key names this start (64 lowercase
// hex digits, random): asked again with the same key, the server answers
// with the session that key started, its tables with their Status, and
// makes no other. A refusal is an *Error: see Refusal for the 409s.
func (c *Client) StartSession(ctx context.Context, challenger, key string) (Session, error) {
	const op = "POST /v1/sessions"
	body, err := json.Marshal(map[string]string{"challenger": challenger})
	if err != nil {
		return Session{}, err
	}
	resp, err := c.doWith(ctx, op, http.MethodPost, "/v1/sessions", "application/json", bytes.NewReader(body), map[string]string{"Idempotency-Key": key})
	if err != nil {
		return Session{}, err
	}
	defer resp.Body.Close()
	var s Session
	if err := decode(op, resp.Body, maxReply, &s); err != nil {
		return Session{}, err
	}
	if err := checkSession(s, challenger); err != nil {
		return Session{}, fmt.Errorf("%s: %w: %v", op, ErrBadSession, err)
	}
	return s, nil
}

// checkSession is what makes s playable: an id, the challenger asked
// for, five different defenders, each bot's sizes, a time when it ends, and
// tables numbered from 1, each with a seed, hands and the six bots in its
// chairs, the challenger in chair 0; no more tables and hands than MostTables
// and MostHands.
func checkSession(s Session, challenger string) error {
	switch {
	case s.ID == "" || url.PathEscape(s.ID) != s.ID:
		return fmt.Errorf("session id %q", s.ID)
	case s.Challenger != challenger:
		return fmt.Errorf("its challenger is %q, not %q", s.Challenger, challenger)
	case len(s.Defenders) != 5:
		return fmt.Errorf("%d defenders, not 5", len(s.Defenders))
	case len(s.Tables) == 0:
		return errors.New("no tables")
	case len(s.Tables) > MostTables:
		return fmt.Errorf("it has %d tables, and this botpoker plays at most %d. Update botpoker: %s", len(s.Tables), MostTables, version.Steps)
	case s.ExpiresAt.IsZero():
		return errors.New("it doesn't say when it ends (expires_at)")
	}
	six := append([]string{challenger}, s.Defenders...)
	for i, fp := range six {
		if !fingerprint.Valid(fp) || slices.Index(six, fp) != i {
			return fmt.Errorf("its bots %q are not six different fingerprints", six)
		}
	}
	if len(s.Bots) != len(six) {
		return fmt.Errorf("it describes %d of its 6 bots", len(s.Bots))
	}
	for i, b := range s.Bots {
		if b.Fingerprint != six[i] || b.Name == "" || b.WasmBytes <= 0 || b.WasmBytes > limits.WasmBytes || b.DataBytes < 0 || b.DataBytes > limits.DataBytes {
			return fmt.Errorf("bot %d is described as %q, fingerprint %q, of %d wasm bytes and %d data bytes", i+1, b.Name, b.Fingerprint, b.WasmBytes, b.DataBytes)
		}
	}
	want := slices.Sorted(slices.Values(six))
	for i, t := range s.Tables {
		switch {
		case t.N != i+1:
			return fmt.Errorf("table %d is numbered %d", i+1, t.N)
		case t.Seed == 0:
			return fmt.Errorf("table %d has no seed", t.N)
		case t.Hands < 1:
			return fmt.Errorf("table %d has %d hands", t.N, t.Hands)
		case t.Hands > MostHands:
			return fmt.Errorf("table %d has %d hands, and this botpoker plays at most %d. Update botpoker: %s", t.N, t.Hands, MostHands, version.Steps)
		case len(t.Seats) != 6 || t.Seats[0] != challenger:
			return fmt.Errorf("table %d's seats %q do not have the challenger in chair 0", t.N, t.Seats)
		case !slices.Equal(slices.Sorted(slices.Values(t.Seats)), want):
			return fmt.Errorf("table %d's seats %q are not the session's six bots", t.N, t.Seats)
		}
	}
	return nil
}

// refusals are the marks of each status.
var refusals = map[int][]string{
	http.StatusConflict:              {"open_session", "session_closed", "retired", "pool", "returned"},
	http.StatusBadRequest:            {"bad_table"},
	http.StatusRequestEntityTooLarge: {"bad_table"},
	http.StatusGone:                  {"too_late"},
}

// Refusal is the mark of the league's own refusal of a start or an upload:
// "open_session" (the coach has a session open: see OpenSessionOf),
// "session_closed" (the session this start key started has closed: see
// ClosedSessionOf), "retired" (the challenger is retired), "pool" (the pool can't seat five
// defenders), "returned" (the table was returned already, with another body),
// "bad_table" (what is in it is wrong) or "too_late" (the session has closed).
// The first two carry an object, the others are true.
// It is "" for any other error, whatever its status: a proxy may have answered,
// and what was asked may have been done all the same.
func Refusal(err error) string {
	var e *Error
	if !errors.As(err, &e) {
		return ""
	}
	var said map[string]json.RawMessage
	if json.Unmarshal(e.Body, &said) != nil {
		return ""
	}
	for _, k := range refusals[e.Status] {
		v := string(said[k])
		if object := k == "open_session" || k == "session_closed"; object && strings.HasPrefix(v, "{") || !object && v == "true" {
			return k
		}
	}
	return ""
}

// OpenSessionOf is the open session a refusal names, if err is that
// refusal.
func OpenSessionOf(err error) (OpenSession, bool) {
	var e *Error
	if Refusal(err) != "open_session" || !errors.As(err, &e) {
		return OpenSession{}, false
	}
	var said struct {
		Open *OpenSession `json:"open_session"`
	}
	if json.Unmarshal(e.Body, &said) != nil || said.Open == nil || said.Open.ID == "" {
		return OpenSession{}, false
	}
	return *said.Open, true
}

// ClosedSession is a session that can't be played on, as the server names it
// when its start is sent again.
type ClosedSession struct {
	ID       string    `json:"id"`
	State    string    `json:"state"`
	ClosedAt time.Time `json:"closed_at"`
	Missing  int       `json:"missing"`
	Tables   int       `json:"tables"`
}

// ClosedSessionOf is the closed session a refusal names, if err is that
// refusal.
func ClosedSessionOf(err error) (ClosedSession, bool) {
	var e *Error
	if Refusal(err) != "session_closed" || !errors.As(err, &e) {
		return ClosedSession{}, false
	}
	var said struct {
		Closed ClosedSession `json:"session_closed"`
	}
	if json.Unmarshal(e.Body, &said) != nil || said.Closed.ID == "" {
		return ClosedSession{}, false
	}
	return said.Closed, true
}

// CurrentSession is the signed-in coach's open session, each table with
// its status; false when the server says the coach has none open. Any error
// is no word on that.
func (c *Client) CurrentSession(ctx context.Context) (Session, bool, error) {
	const path = "/v1/sessions/current"
	s, err := c.readSession(ctx, path)
	switch {
	case marked(err, http.StatusNotFound, "none_open"):
		return Session{}, false, nil
	case err != nil:
		return Session{}, false, err
	case s.State != "open":
		return Session{}, false, fmt.Errorf("GET %s: %w: it is %s", path, ErrBadSession, s.State)
	}
	return s, true, nil
}

// The server's word on a session asked for by name. Any other error is no
// word at all: the session may be there or not, open or closed.
var (
	ErrNoSession = errors.New("the server knows no such league session")
	ErrNotYours  = errors.New("the league session is another coach's")
)

// OwnSession is the signed-in coach's session id, open or closed (State),
// each table with its status: ErrNoSession if the server has none with that
// id, ErrNotYours if it is another coach's. For a start whose answer never
// came, id is sessionid.Of; ErrNoSession is then final only if the start
// can't still be on its way.
func (c *Client) OwnSession(ctx context.Context, id string) (Session, error) {
	path := "/v1/sessions/" + url.PathEscape(id)
	s, err := c.readSession(ctx, path)
	switch {
	case marked(err, http.StatusNotFound, "no_session"):
		return Session{}, ErrNoSession
	case marked(err, http.StatusForbidden, "not_yours"):
		return Session{}, ErrNotYours
	case err != nil:
		return Session{}, err
	case s.ID != id:
		return Session{}, fmt.Errorf("GET %s: %w: it is session %q", path, ErrBadSession, s.ID)
	}
	return s, nil
}

// readSession is the session the server shows at path, checked whole.
func (c *Client) readSession(ctx context.Context, path string) (Session, error) {
	op := "GET " + path
	resp, err := c.do(ctx, op, http.MethodGet, path, "", nil)
	if err != nil {
		return Session{}, err
	}
	defer resp.Body.Close()
	var s Session
	if err := decode(op, resp.Body, maxReply, &s); err != nil {
		return Session{}, err
	}
	err = checkSession(s, s.Challenger)
	if err == nil {
		err = checkStanding(s)
	}
	if err != nil {
		return Session{}, fmt.Errorf("%s: %w: %v", op, ErrBadSession, err)
	}
	return s, nil
}

// checkStanding is what makes s's word on its tables usable: a state and
// statuses this botpoker knows, which upload counted for each table
// returned, and no table still to come in a closed session.
func checkStanding(s Session) error {
	if !slices.Contains([]string{"open", "done", "abandoned", "expired"}, s.State) {
		return fmt.Errorf("its state is %q", s.State)
	}
	for _, t := range s.Tables {
		switch {
		case t.Status == "issued" && s.State == "open", t.Status == "missing" && s.State != "open" && s.State != "done":
		case t.Status == "returned" && fingerprint.Valid(t.BodySHA256):
		default:
			return fmt.Errorf("it is %s, with table %d %q, its upload %q", s.State, t.N, t.Status, t.BodySHA256)
		}
	}
	return nil
}

// marked says whether err is the server's refusal with that status and mark.
func marked(err error, status int, mark string) bool {
	var e *Error
	var said map[string]json.RawMessage
	return errors.As(err, &e) && e.Status == status && json.Unmarshal(e.Body, &said) == nil && string(said[mark]) == "true"
}

// TableUpload is one played table of a session, as the server takes it:
// each chair's result (seats in the ticket's chair order) and each hand's
// net per chair. Figures, if there are any, are a figures.Table: what the hands
// add up to for each bot, for the website.
type TableUpload struct {
	Hands           int             `json:"hands"`
	Seats           []UploadSeat    `json:"seats"`
	Nets            [][]int         `json:"nets"`
	Digest          string          `json:"digest"`
	SDKVersion      string          `json:"sdk_version"`
	BotpokerVersion string          `json:"botpoker_version"`
	Figures         json.RawMessage `json:"figures,omitempty"`
}

// UploadSeat is one chair of an uploaded table: the bot issued to it,
// the chair's net over every hand (the bot's, then any stand-in's), the
// hands the bot itself played, and its fault if it had one: the hand it
// faulted in (0 for one that never played a hand), the fault's kind and
// what it said. FaultDecision is the decision it faulted in, of all the
// bot's own at the table, from 1; 0 for a fault as it loaded. MemoryLimit is
// the most wasm memory it was allowed, in bytes.
type UploadSeat struct {
	Fingerprint   string `json:"fingerprint"`
	Chips         int64  `json:"chips"`
	BotHands      int    `json:"bot_hands"`
	Fault         string `json:"fault"`
	FaultHand     int    `json:"fault_hand"`
	FaultKind     string `json:"fault_kind"`
	FaultDecision int    `json:"fault_decision"`
	MemoryLimit   uint64 `json:"memory_limit"`
}

// WireFault is a fault's text as an upload carries it: all of it if it
// fits in limits.FaultBytes, else the longest start of it, cut between two
// characters, that does. Bytes that are not UTF-8 become U+FFFD, as they
// would on the way.
func WireFault(fault string) string {
	fault = strings.ToValidUTF8(fault, "\uFFFD")
	if limits.FaultSize(fault) <= limits.FaultBytes {
		return fault
	}
	room := limits.FaultBytes - limits.FaultSize("") // its quotes
	for i, r := range fault {
		// encoding/json writes each character on its own: the sizes add up.
		if room -= limits.FaultSize(string(r)) - 2; room < 0 {
			return fault[:i]
		}
	}
	return fault
}

// ErrTableAnswerLost accompanies ErrUnreachable when a table upload
// acquired a connection: the request may have reached the server.
var ErrTableAnswerLost = errors.New("the table upload may have reached the server")

// UploadTable sends table n of session id, body as json.Marshal made it
// from a TableUpload: the same bytes on every try, so a retry after a lost
// answer is the same upload. A table the server already has with this
// body answers as the first upload did. Refusal says whether an
// error is the league's word on it.
func (c *Client) UploadTable(ctx context.Context, id string, n int, body []byte) error {
	op := fmt.Sprintf("POST /v1/sessions/%s/tables/%d", id, n)
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	resp, err := c.do(ctx, op, http.MethodPost, "/v1/sessions/"+url.PathEscape(id)+"/tables/"+strconv.Itoa(n), "application/json", bytes.NewReader(body))
	if err != nil {
		if connected.Load() && errors.Is(err, ErrUnreachable) {
			return fmt.Errorf("%w: %w", err, ErrTableAnswerLost)
		}
		return err
	}
	defer resp.Body.Close()
	var got struct {
		Table   string `json:"table"`
		Counted bool   `json:"counted"`
	}
	if err := decode(op, resp.Body, maxReply, &got); err != nil {
		return err
	}
	if want := id + "/" + strconv.Itoa(n); got.Table != want || !got.Counted {
		return fmt.Errorf("%s: the server answered %d naming table %q, counted %v, not %q counted, so whether it has the table is unknown",
			op, resp.StatusCode, got.Table, got.Counted, want)
	}
	return nil
}

// Abandoned is the server's answer to giving up a session: the session's
// missing tables, and when the coach's cooldown ends (zero for none: no
// table went missing, or the server keeps none).
type Abandoned struct {
	Missing       int
	CooldownUntil time.Time
}

// Abandon gives up the tables of session id the server does not have: the
// server counts them missing. It answers how many it made missing, and
// the coach's cooldown; asking again for a session already closed answers
// as the first time did.
func (c *Client) Abandon(ctx context.Context, id string) (Abandoned, error) {
	op := "POST /v1/sessions/" + id + "/abandon"
	resp, err := c.do(ctx, op, http.MethodPost, "/v1/sessions/"+url.PathEscape(id)+"/abandon", "application/json", bytes.NewReader([]byte("{}")))
	if err != nil {
		return Abandoned{}, err
	}
	defer resp.Body.Close()
	var got struct {
		Missing       *int      `json:"missing"`
		CooldownUntil time.Time `json:"cooldown_until"`
	}
	if err := decode(op, resp.Body, maxReply, &got); err != nil {
		return Abandoned{}, err
	}
	if got.Missing == nil || *got.Missing < 0 {
		return Abandoned{}, fmt.Errorf("%s: the server answered %d with no count of missing tables, so whether the session is closed is unknown", op, resp.StatusCode)
	}
	return Abandoned{Missing: *got.Missing, CooldownUntil: got.CooldownUntil}, nil
}

// CooldownOf is when the coach's cooldown ends, if err is the server
// refusing a session for it: a 429 marked cooldown, because a table of
// theirs went missing a short while ago.
func CooldownOf(err error) (time.Time, bool) { return refusedUntil(err, "cooldown") }

// RestingOf is when the bot's rest ends, if err is the server refusing a
// session for it: a 429 marked resting, because the bot failed at a league
// table a short while ago.
func RestingOf(err error) (time.Time, bool) { return refusedUntil(err, "resting") }

// refusedUntil is the time a 429 gives as why+"_until", if it is marked why.
func refusedUntil(err error, why string) (time.Time, bool) {
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusTooManyRequests {
		return time.Time{}, false
	}
	var said map[string]json.RawMessage
	var is bool
	var until time.Time
	if json.Unmarshal(e.Body, &said) != nil || json.Unmarshal(said[why], &is) != nil || json.Unmarshal(said[why+"_until"], &until) != nil || !is || until.IsZero() {
		return time.Time{}, false
	}
	return until, true
}
