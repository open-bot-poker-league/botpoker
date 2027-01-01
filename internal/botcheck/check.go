// Package botcheck says whether a WebAssembly module can be played as a
// bot: Check (the arena's load-time preflight and the module's ABI
// version) and FitsBeside (whether the module's starting memory fits
// beside its data in one seat).
package botcheck

import (
	"context"
	"errors"
	"io/fs"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/session"
)

// Check is the compiled module if wasm can be run as a bot, or why not.
// It is the arena's own check (arena.Compile, by way of session.Compile,
// which compiles a module once in a process: valid wasm, WASI preview 1
// imports only, the guest ABI's exports), and then the module loaded as
// far as the host reads its ABI version and buffer (Program.CheckABI),
// under a seat's limits on the load.
// Passing means only that this load-time preflight passed: bot_start
// and every later call can still fault. The reason is one line, without
// the package prefix; it is a *Failed if the check itself failed, which
// says nothing about the module. ctx stops the compile (session.Compile).
func Check(ctx context.Context, wasm []byte) (*arena.Program, error) {
	return CheckWith(ctx, wasm, func(p *arena.Program) (*arena.Fault, error) {
		_, f, err := p.CheckABI(session.Limits())
		return f, err
	})
}

// CheckWith is Check with the module loaded by checkABI, which gives back
// CheckABI's fault: for a program that runs no bot in its own process.
func CheckWith(ctx context.Context, wasm []byte, checkABI func(*arena.Program) (*arena.Fault, error)) (*arena.Program, error) {
	p, err := session.Compile(ctx, wasm)
	if err == nil {
		var f *arena.Fault
		if f, err = checkABI(p); err != nil {
			err = &Failed{err}
		} else if f != nil && f.Kind == arena.FaultHost {
			err = &Failed{errors.New(f.Detail)}
		} else if f != nil {
			err = errors.New(f.Detail)
		}
		if err != nil {
			session.Forget(p) // refused: this process keeps no module it won't play
		}
	}
	if err == nil {
		return p, nil
	}
	if errors.As(err, new(*fs.PathError)) { // the compile's, for a failure of this computer's
		err = &Failed{err}
	}
	if errors.As(err, new(*Failed)) {
		return nil, err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(err.Error()), "\n")
	return nil, errors.New(strings.TrimPrefix(line, "arena: "))
}

// Failed is a check that could not be made: this computer's trouble, or
// botpoker's, and not the module's.
type Failed struct{ err error }

func (e *Failed) Error() string { return e.err.Error() }
func (e *Failed) Unwrap() error { return e.err }

// FitsBeside says whether the module wasm, a six-seat bot the ordinary
// check has passed, fits beside data bytes of data (session.Fits): ""
// if it does, else why not (session.TooLittleMemory). It compiles the
// module and runs none of it, so nothing it does can time out or fault
// here; err is only botcheck's own failure (a module it cannot compile).
func FitsBeside(ctx context.Context, wasm []byte, data uint64) (refused string, err error) {
	p, err := session.Compile(ctx, wasm)
	if err != nil {
		return "", err
	}
	var r *session.Refused
	if err := session.Fits(p, data); errors.As(err, &r) {
		return r.Reason, nil
	} else if err != nil {
		return "", err
	}
	return "", nil
}
