// Package client talks to an Open Bot Poker League server: the pool of
// published bots, each bot's files, league sessions and their tables, and
// feedback. Every
// command that reaches the server goes through it.
//
// An error from a Client is always the server's or the network's: it could
// not be reached, it refused (an *Error), or what it sent was wrong.
package client

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/version"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// Limits on what is read from the server, beyond the files a pool entry
// names.
const (
	maxListing = 64 << 20 // the pool listing
	maxReply   = 1 << 20  // any other JSON reply, or an error's body
)

// ErrUnreachable is wrapped by every error that came from not reaching the
// server at all.
var ErrUnreachable = errors.New("the server could not be reached")

// Error is the server's refusal: its HTTP status and what it said.
type Error struct {
	Op      string // what was asked, as "GET /v1/pool"
	Status  int
	Message string // the server's "error" field, else its body
	Body    []byte // the whole reply, for callers that read more (a 409's entry)
	// RetryAfter is how long the server asked to be left alone (its
	// Retry-After, in seconds), 0 when it didn't say.
	RetryAfter time.Duration
}

// NeedsSignIn says whether err is the server asking for a sign-in: a 401,
// whether no token was sent or the one sent is not one it takes.
func NeedsSignIn(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusUnauthorized
}

// Gone says whether err is the server saying a bot is gone for good: a
// 410, as for a retired bot whose files it no longer keeps.
func Gone(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusGone
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: the server answered %d %s: %s", e.Op, e.Status, http.StatusText(e.Status), e.Message)
}

// Client is one server.
type Client struct {
	base     string // scheme and host, with any path, without a trailing slash
	http     *http.Client
	token    string    // sent on every request when set
	versions *Versions // told the server's botpoker versions, when set
}

// Versions keeps the botpoker versions a server last named in an answer
// (headers Botpoker-Current and Botpoker-Minimum). Safe for concurrent use.
type Versions struct {
	mu               sync.Mutex
	current, minimum string
}

// Behind is how to update, if the server named a current botpoker newer
// than this one; ok is false if it didn't, or named no version.
func (v *Versions) Behind() (u version.Update, ok bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !version.Older(sdk.Version, v.current) {
		return version.Update{}, false
	}
	minimum := v.minimum
	if _, valid := version.Parse(minimum); !valid {
		minimum = ""
	}
	return version.Update{Version: sdk.Version, Current: v.current, Minimum: minimum, Steps: version.Steps}, true
}

// Below is how to update, if the server named a minimum botpoker newer
// than this one: it takes no publish or results from this botpoker.
func (v *Versions) Below() (u version.Update, ok bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !version.Older(sdk.Version, v.minimum) {
		return version.Update{}, false
	}
	return version.Update{Version: sdk.Version, Current: v.current, Minimum: v.minimum, Steps: version.Steps}, true
}

func (v *Versions) see(h http.Header) {
	current, minimum := h.Get(version.HeaderCurrent), h.Get(version.HeaderMinimum)
	if current == "" {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.current, v.minimum = current, minimum
}

// Tell makes c, and the clients made from it (WithToken), record the
// botpoker versions every answer names in v.
func (c *Client) Tell(v *Versions) { c.versions = v }

// UserAgent is what every request says it comes from: botpoker and its
// version, so the server can record which botpoker made an upload.
var UserAgent = "botpoker/" + sdk.Version

// WithToken is c signing its requests in with token, as
// "Authorization: Bearer <token>".
func (c *Client) WithToken(token string) *Client {
	signed := *c
	signed.token = token
	return &signed
}

// New is a client of the server at base, as http://localhost:8790.
func New(base string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("server %q is not an http:// or https:// address", base)
	}
	base = spelled(u)
	if err := config.CheckHTTP(u); err != nil {
		return nil, &InsecureServer{Base: base, cause: err}
	}
	return &Client{base: base, http: &http.Client{CheckRedirect: checkRedirect}}, nil
}

// InsecureServer identifies the old settings or sign-in that logout can
// forget without connecting to the server.
type InsecureServer struct {
	Base  string
	cause error
}

func (e *InsecureServer) Error() string { return e.cause.Error() }

type redirectError struct{ from, to string }

func (e *redirectError) Error() string {
	return fmt.Sprintf("the server at %q sent botpoker on to %q, and botpoker didn't follow. Check the server's address", e.from, e.to)
}

// RedirectRefused reports that the server tried to send the request to a
// different address, which the client did not contact.
func RedirectRefused(err error) bool {
	var redirect *redirectError
	return errors.As(err, &redirect)
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	from, to := origin(via[len(via)-1].URL), origin(req.URL)
	if from != to {
		return &redirectError{from, to}
	}
	if len(via) >= 10 { // net/http's default limit
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

// An origin is scheme, host and port; no path, query, or credentials.
func origin(u *url.URL) string {
	return spelled(&url.URL{Scheme: u.Scheme, Host: u.Host})
}

// spelled is u as every spelling of the same address comes out, since sign-ins
// and sessions are saved under it: its host in lower case, without the port
// its scheme has anyway or a slash at the end.
func spelled(u *url.URL) string {
	v := *u
	v.Host = strings.ToLower(v.Host)
	if port := v.Port(); port == "" || port == map[string]string{"http": "80", "https": "443"}[v.Scheme] {
		v.Host = strings.TrimSuffix(v.Host, ":"+port)
	}
	return strings.TrimRight(v.String(), "/")
}

// Base is the server's address, as given to New but in its one spelling.
func (c *Client) Base() string { return c.base }

// Entry is one bot in the pool.
type Entry struct {
	Fingerprint string    `json:"fingerprint"`
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Coach       string    `json:"coach"`
	PublishedAt time.Time `json:"shared_at"`
	WasmBytes   int64     `json:"wasm_bytes"`
	DataBytes   int64     `json:"data_bytes"`
	// MemoryPeak is the most wasm memory the bot held when it was measured,
	// in bytes; 0 if it never was. limits.MemoryBudget is what it is allowed.
	MemoryPeak int64 `json:"memory_peak,omitempty"`
	// Beginner is set by the server's operator, never by a publish: the bot
	// is one of the Starter Bots that starter tables draw from. The field
	// keeps the bots' first name: botpokers already installed read it.
	Beginner bool `json:"beginner"`
}

// Pool is every bot published on the server.
func (c *Client) Pool(ctx context.Context) ([]Entry, error) {
	const op = "GET /v1/pool"
	resp, err := c.do(ctx, op, http.MethodGet, "/v1/pool", "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var pool []Entry
	if err := decode(op, resp.Body, maxListing, &pool); err != nil {
		return nil, err
	}
	for _, e := range pool {
		if !fingerprint.Valid(e.Fingerprint) {
			return nil, fmt.Errorf("%s: an entry's fingerprint %q is not 64 lowercase hex digits", op, e.Fingerprint)
		}
	}
	return pool, nil
}

// Feedback is a message to the server's operators.
type Feedback struct {
	Text       string         `json:"text"`
	SDKVersion string         `json:"sdk_version"`
	OS         string         `json:"os"`
	Arch       string         `json:"arch"`
	Coach      string         `json:"coach,omitempty"`
	Run        *scores.Scores `json:"run,omitempty"` // one run's scores
}

// FeedbackBody is f as PostFeedback sends it: indented JSON, for a
// person to read too.
func FeedbackBody(f Feedback) ([]byte, error) {
	return json.MarshalIndent(f, "", "  ")
}

// PostFeedback sends feedback, body as FeedbackBody made it, and returns
// the id the server filed it under.
func (c *Client) PostFeedback(ctx context.Context, body []byte) (string, error) {
	const op = "POST /v1/feedback"
	resp, err := c.do(ctx, op, http.MethodPost, "/v1/feedback", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var filed struct {
		ID string `json:"id"`
	}
	if err := decode(op, resp.Body, maxReply, &filed); err != nil {
		return "", err
	}
	if filed.ID == "" {
		return "", fmt.Errorf("%s: the server answered %d with no id, so whether it kept the message is unknown", op, resp.StatusCode)
	}
	return filed.ID, nil
}

// Bot is a published bot's files, as botpoker keeps them.
type Bot struct {
	Fingerprint string
	Wasm        string // the module
	Data        string // its data folder, empty when it has no data
}

func validateFetch(e Entry) error {
	if !fingerprint.Valid(e.Fingerprint) {
		return fmt.Errorf("fetch: %q is not a fingerprint", e.Fingerprint)
	}
	if e.WasmBytes <= 0 || e.WasmBytes > limits.WasmBytes || e.DataBytes < 0 || e.DataBytes > limits.DataBytes {
		return fmt.Errorf("fetch %s: the pool lists %d wasm bytes and %d data bytes", fingerprint.Short(e.Fingerprint), e.WasmBytes, e.DataBytes)
	}
	return nil
}

// Cached checks a pool bot without writing or taking the home lock.
func Cached(e Entry, dir string) (Bot, bool) {
	if validateFetch(e) != nil {
		return Bot{}, false
	}
	bot, err := check(dir, e.Fingerprint)
	return bot, err == nil
}

// Fetch puts pool bot e's files in folder dir (bot.wasm and data/) and
// returns where they are. Files already there are used when they still
// have e's fingerprint. Downloaded files are kept only when their
// fingerprint is e's; any other answer is an error. The folder's parent
// must exist: the download is made beside it, then moved into place. The
// caller must hold the home run lock.
func (c *Client) Fetch(ctx context.Context, e Entry, dir string) (Bot, error) {
	if err := validateFetch(e); err != nil {
		return Bot{}, err
	}
	bot, err := keep(dir, e.Fingerprint, func(tmp string) error { return c.download(ctx, e, tmp) })
	var other *otherFiles
	if errors.As(err, &other) {
		return Bot{}, fmt.Errorf("fetch %s: %w", fingerprint.Short(e.Fingerprint), err)
	}
	return bot, err
}

// Unpack puts pool bot e's files, wasm and data (its data.tar) as the
// server keeps them, in folder dir, which must be empty, and returns where
// they are. It is an error if their fingerprint is not e's.
func Unpack(e Entry, wasm, data io.Reader, dir string) (Bot, error) {
	if err := writeFile(filepath.Join(dir, "bot.wasm"), wasm, e.WasmBytes); err != nil {
		return Bot{}, err
	}
	if err := untar(data, filepath.Join(dir, "data"), e.DataBytes); err != nil {
		return Bot{}, err
	}
	return check(dir, e.Fingerprint)
}

// download writes e's wasm to dir/bot.wasm and its data.tar unpacked to
// dir/data/, reading no more than e says they hold.
func (c *Client) download(ctx context.Context, e Entry, dir string) error {
	base := "/v1/bots/" + e.Fingerprint
	op := "GET " + base + "/wasm"
	resp, err := c.do(ctx, op, http.MethodGet, base+"/wasm", "", nil)
	if err != nil {
		return err
	}
	err = writeFile(filepath.Join(dir, "bot.wasm"), resp.Body, e.WasmBytes)
	resp.Body.Close()
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	op = "GET " + base + "/data.tar"
	resp, err = c.do(ctx, op, http.MethodGet, base+"/data.tar", "", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body := io.LimitReader(resp.Body, e.DataBytes+limits.TarSlack)
	if err := untar(body, filepath.Join(dir, "data"), e.DataBytes); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	// The tar ends before the reply does (padding): read the reply to its
	// end, so a connection cut short is an error and not a download.
	if _, err := io.Copy(io.Discard, body); err != nil {
		return fmt.Errorf("%s: %w: %v", op, ErrUnreachable, err)
	}
	// At exactly the budget the limit reader ends by itself: the reply must
	// end there too, with a clean EOF. A byte more is too much; any other
	// error is a connection cut short.
	var one [1]byte
	for {
		n, err := resp.Body.Read(one[:])
		if n > 0 {
			return fmt.Errorf("%s: more than %d bytes after the data", op, limits.TarSlack)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w: %v", op, ErrUnreachable, err)
		}
	}
}

// writeFile copies r to a new file name, refusing more than max bytes.
func writeFile(name string, r io.Reader, max int64) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, max+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > max {
		err = fmt.Errorf("more than the %d bytes the pool lists", max)
	}
	return err
}

// untar unpacks a data.tar into dir: its regular files, at paths
// fingerprint.CheckPath takes, at most limits.DataFiles of them and max bytes
// in all. Folders are passed over: a file brings those it lies in, and nothing
// limits how many empty ones a tar holds.
func untar(r io.Reader, dir string, max int64) error {
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(r)
	left := max
	for files := 0; ; {
		hd, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch hd.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeReg:
		default:
			return fmt.Errorf("%q is not a regular file or folder", hd.Name)
		}
		if files++; files > limits.DataFiles {
			return fmt.Errorf("the data holds more than %d files, the limit", limits.DataFiles)
		}
		name := strings.TrimPrefix(hd.Name, "./")
		if err := fingerprint.CheckPath(name); err != nil {
			return err
		}
		to := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := writeFile(to, tr, left); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		left -= hd.Size
	}
}

// do sends one request and returns a 2xx reply; any other is an *Error.
func (c *Client) do(ctx context.Context, op, method, path, contentType string, body io.Reader) (*http.Response, error) {
	return c.doWith(ctx, op, method, path, contentType, body, nil)
}

// doWith is do with more headers.
func (c *Client) doWith(ctx context.Context, op, method, path, contentType string, body io.Reader, more map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	for k, v := range more {
		req.Header.Set(k, v)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("User-Agent", UserAgent)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var redirect *redirectError
		if errors.As(err, &redirect) {
			return nil, fmt.Errorf("%s: %w", op, redirect)
		}
		return nil, fmt.Errorf("%s: %w: %v", op, ErrUnreachable, err)
	}
	if c.versions != nil {
		c.versions.see(resp.Header)
	}
	if resp.StatusCode/100 == 2 {
		return resp, nil
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	e := &Error{Op: op, Status: resp.StatusCode, Body: raw, Message: strings.TrimSpace(string(raw))}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		e.RetryAfter = time.Duration(min(s, 3600)) * time.Second
	}
	var said struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &said) == nil && said.Error != "" {
		e.Message = said.Error
	}
	// A refusal can quote what a coach wrote, and a body that is not the
	// server's (a proxy's page) can hold anything: printed safely.
	e.Message = botlabel.Escape(e.Message)
	return nil, e
}

// decode reads one JSON value of at most max bytes from r into v.
func decode(op string, r io.Reader, max int64, v any) error {
	raw, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return fmt.Errorf("%s: %w: %v", op, ErrUnreachable, err)
	}
	if int64(len(raw)) > max {
		return fmt.Errorf("%s: the reply is over %d bytes", op, max)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%s: the reply is not what was expected: %v", op, err)
	}
	return nil
}
