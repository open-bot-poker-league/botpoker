//go:build unix

package bothelper

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/credentials"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

func newCheck(t *testing.T, ctx context.Context, path string) (*Check, *arena.Program) {
	t.Helper()
	wasm, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := session.Compile(t.Context(), wasm)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewCheck(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, p
}

// guestPath is a bot whose bot_abi, bot_start and bot_act are these.
func guestPath(t *testing.T, abi, start, act string) string {
	t.Helper()
	wasm, err := wasmtime.Wat2Wasm(`(module (memory (export "memory") 2)
		(func (export "_initialize"))
		(func (export "bot_abi") (result i32) ` + abi + `)
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) ` + start + `)
		(func (export "bot_act") (param i32) (result i64) ` + act + `))`)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bot.wasm")
	if err := os.WriteFile(path, wasm, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A Check answers as its two checks do in this process, whatever the bot does.
func TestACheckAnswersAsHere(t *testing.T) {
	t.Parallel()
	const two, none, fold = "(i32.const 2)", "(i64.const 0)", "(i64.const 0)"
	for name, path := range map[string]string{
		"plays":              modulePath(t, ""),
		"stops in the hands": modulePath(t, "unreachable"),
		"illegal moves":      guestPath(t, two, none, "(i64.const 0x7f00000000)"),
		"another ABI":        guestPath(t, "(i32.const 9)", none, fold),
		"traps at the ABI":   guestPath(t, "unreachable", none, fold),
		"stops as it loads":  guestPath(t, two, "unreachable", fold),
	} {
		t.Run(name, func(t *testing.T) {
			c, p := newCheck(t, t.Context(), path)
			fault, err := c.ABI()
			_, wantFault, wantErr := p.CheckABI(session.Limits(), nil)
			if !reflect.DeepEqual(fault, wantFault) || err != nil || wantErr != nil {
				t.Errorf("the ABI: %+v, %v; here %+v, %v", fault, err, wantFault, wantErr)
			}
			for _, dir := range []string{"", t.TempDir(), "/no such folder"} {
				m, why, err := c.Measure("abc", dir)
				want, wantWhy, wantErr := session.Measure(t.Context(), p, "abc", dir)
				m.Decision, want.Decision = 0, 0 // a time
				if !reflect.DeepEqual(m, want) || why != wantWhy || (err == nil) != (wantErr == nil) || err != nil && err.Error() != wantErr.Error() {
					t.Errorf("the hands, data %q: %+v, %q, %v; here %+v, %q, %v", dir, m, why, err, want, wantWhy, wantErr)
				}
				if errors.As(err, new(*session.NoMemory)) {
					t.Errorf("the hands, data %q: %v", dir, err)
				}
				if errors.As(err, new(*session.Refused)) != errors.As(wantErr, new(*session.Refused)) || errors.Is(err, fs.ErrNotExist) != errors.Is(wantErr, fs.ErrNotExist) {
					t.Errorf("the hands, data %q: %T %v; here %T", dir, err, err, wantErr)
				}
			}
		})
	}
}

// A Check's process doesn't get the coach's token, and gets the rest of the
// environment.
func TestACheckGetsNoToken(t *testing.T) {
	path, file := modulePath(t, ""), filepath.Join(t.TempDir(), "found")
	t.Setenv(childTells, file)
	t.Setenv(credentials.TokenEnv, "a token")
	c, _ := newCheck(t, t.Context(), path)
	if f, err := c.ABI(); f != nil || err != nil {
		t.Fatal(f, err)
	}
	if got, err := os.ReadFile(file); string(got) != "marker" {
		t.Errorf("the process's environment has %q (%v), want only the marker", got, err)
	}
}

const endless = "(loop $l (br $l)) unreachable"

// The end of ctx, or of the process, ends a call at once, also while the bot
// loads. So does the end of the process's input, as when botpoker is killed.
func TestACheckEndsInTheMiddle(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]struct {
		how  func(c *Check, cancel func())
		says string
	}{
		"ctx":     {func(_ *Check, cancel func()) { cancel() }, "context canceled"},
		"killed":  {func(c *Check, _ func()) { c.cmd.Process.Kill() }, "the check could not be finished: the process running it was stopped (killed)"},
		"crashed": {func(c *Check, _ func()) { c.cmd.Process.Signal(syscall.SIGBUS) }, "the check could not be finished: the process running it crashed"},
		"input":   {func(c *Check, _ func()) { c.in.Close() }, "the check could not be finished: "},
	} {
		for at, path := range map[string]string{
			"the ABI":  guestPath(t, endless, "(i64.const 0)", "(i64.const 0)"),
			"the load": guestPath(t, "(i32.const 2)", endless, "(i64.const 0)"),
		} {
			t.Run(name+" in "+at, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				c, _ := newCheck(t, ctx, path)
				ended := make(chan time.Time, 1)
				time.AfterFunc(500*time.Millisecond, func() { ended <- time.Now(); end.how(c, cancel) })
				_, err := c.ABI()
				if err == nil {
					_, _, err = c.Measure("", "")
				}
				if len(ended) == 0 {
					t.Fatalf("over before it was ended: %v", err)
				}
				if took := time.Since(<-ended); err == nil || !strings.HasPrefix(err.Error(), end.says) || took > 5*time.Second {
					t.Errorf("%v after its end: %v, want %q", took, err, end.says)
				}
				if errors.Is(err, context.Canceled) != (name == "ctx") {
					t.Errorf("%v", err)
				}
				if syscall.Kill(c.cmd.Process.Pid, 0) == nil {
					t.Error("the process is still there")
				}
			})
		}
	}
}
