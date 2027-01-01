package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
)

// Module is a bot compiled once, to seat as often as a run needs it: its
// program and its data.
type Module struct {
	prog *arena.Program
	data fs.FS
}

// compiled is every module compiled in this process, by its sha: a module
// seated at several tables compiles once. A Program starts any number of
// bots, concurrently.
var compiled = &programCache{compile: inProcess}

// inProcess is arena.Compile, which no ctx stops.
func inProcess(_ context.Context, wasm []byte) (*arena.Program, error) { return arena.Compile(wasm) }

// programCache compiles each module once and keeps it for the life of the
// process, or until it is forgotten. Different modules compile at the same
// time; a second ask for a module being compiled waits for that compile
// and gets what it gave, unless its own ctx ends first. A module that
// fails to compile is not kept, nor one a check refuses after compiling it
// (forget), so a later ask compiles it again; one whose compile stopped
// because its asker's ctx ended is compiled again by a waiter whose ctx
// has not.
type programCache struct {
	compile func(ctx context.Context, wasm []byte) (*arena.Program, error)
	mu      sync.Mutex
	by      map[string]*compiling
}

// compiling is a module's compile: done closes when it has finished.
type compiling struct {
	done    chan struct{}
	prog    *arena.Program
	err     error
	stopped bool // it failed after its asker's ctx ended
}

// get is the program of wasm. ctx ends a wait for another ask's compile,
// and stops a compile that can be stopped: the error is then ctx's.
func (c *programCache) get(ctx context.Context, wasm []byte) (*arena.Program, error) {
	sum := sha256.Sum256(wasm)
	sha := hex.EncodeToString(sum[:]) // as Program.SHA256
	for {
		c.mu.Lock()
		if e, ok := c.by[sha]; ok {
			c.mu.Unlock()
			select {
			case <-e.done:
			case <-ctx.Done():
				select {
				case <-e.done: // finished as well: its answer stands
				default:
					return nil, ctx.Err()
				}
			}
			if e.stopped && ctx.Err() == nil {
				continue // its asker stopped it, not this one: compile it again
			}
			return e.prog, e.err
		}
		if c.by == nil {
			c.by = map[string]*compiling{}
		}
		e := &compiling{done: make(chan struct{})}
		c.by[sha] = e
		c.mu.Unlock()
		e.prog, e.err = c.compile(ctx, wasm)
		if e.err != nil {
			e.stopped = ctx.Err() != nil
			c.mu.Lock()
			delete(c.by, sha)
			c.mu.Unlock()
		}
		close(e.done)
		return e.prog, e.err
	}
}

// forget drops p, if the cache holds it, so that the cache keeps no
// module a check refused. Whoever holds p may still use it.
func (c *programCache) forget(p *arena.Program) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.by[p.SHA256()]; ok {
		select {
		case <-e.done:
			if e.prog == p {
				delete(c.by, p.SHA256())
			}
		default: // a compile under way is a later ask's, not p
		}
	}
}

// Compile is wasm's program, compiled once in this process (arena.Compile,
// or what CompileWith set, and its errors): a module checked and then
// played compiles once. ctx stops a compile CompileWith's can stop
// (arena.Compile's runs to its end) and a wait for another ask's: the
// error is then ctx's.
func Compile(ctx context.Context, wasm []byte) (*arena.Program, error) {
	return compiled.get(ctx, wasm)
}

// CompileWith sets how Compile and Load compile a module they haven't
// yet: arena.Compile unless set. A program that runs bots it didn't
// build sets compilechild.Compile, before it loads any. It drops every
// program kept so far.
func CompileWith(compile func(ctx context.Context, wasm []byte) (*arena.Program, error)) {
	compiled = &programCache{compile: compile}
}

// Forget drops p from the programs Compile and Load keep: a check that
// refuses a module it compiled calls it, so the process does not hold on
// to a module it will not play.
func Forget(p *arena.Program) { compiled.forget(p) }

// Load is a bot given by its name (for errors), the path of its module (a
// .wasm file, or a Go bot's package directory, built here) and its data
// directory, if it has one ("" if not), with its module compiled (as
// Compile, ctx and all).
func Load(ctx context.Context, name, path, dataDir string) (*Module, error) {
	return load(ctx, name, path, func() (fs.FS, error) {
		if dataDir == "" {
			return nil, nil
		}
		return dataFiles(dataDir)
	})
}

func load(ctx context.Context, name, path string, data func() (fs.FS, error)) (*Module, error) {
	var wasm []byte
	var err error
	if strings.HasSuffix(path, ".wasm") {
		wasm, err = os.ReadFile(path)
	} else {
		wasm, err = arena.Build(path)
	}
	if err != nil {
		return nil, fmt.Errorf("session: %s: %w", botlabel.Show(name), err) // a build here: this computer's own compiler output
	}
	m := &Module{}
	if m.data, err = data(); err != nil {
		return nil, &loadError{"session: " + botlabel.Show(name) + "'s data: ", err}
	}
	if m.prog, err = compiled.get(ctx, wasm); err != nil {
		return nil, &loadError{"session: " + botlabel.Show(name) + ": ", err}
	}
	return m, nil
}

// loadError is why a bot's module or data would not load. A pool bot's
// label, its module's import and export names and its data file names are
// all another coach's text, so Error escapes them (botlabel); Unwrap keeps
// the error itself for errors.Is and errors.As.
type loadError struct {
	prefix string
	err    error
}

func (e *loadError) Error() string { return e.prefix + botlabel.Escape(e.err.Error()) }
func (e *loadError) Unwrap() error { return e.err }

// Listing is a bot's files as they were when it was checked: its module, and
// the data files it had then, each with its size and time.
type Listing struct {
	path  string
	data  fs.FS             // the data files listed; nil for no data directory
	files map[string]string // each file's place on this computer, by name; the module's name is ""
	stats map[string]string // each file's size and time, by name
}

// List lists the files of a bot given as Load is given it, a module already
// built. It reads none of them.
func List(path, dataDir string) (*Listing, error) {
	l := &Listing{path: path, files: map[string]string{}, stats: map[string]string{}}
	if dataDir != "" {
		files, err := dataFiles(dataDir)
		if err != nil {
			return nil, err
		}
		l.data = files
		maps.Copy(l.files, files)
	}
	l.files[""] = path
	for name, host := range l.files {
		stat, err := sizeAndTime(host)
		if err != nil {
			return nil, err
		}
		l.stats[name] = stat
	}
	return l, nil
}

func sizeAndTime(host string) (string, error) {
	info, err := os.Stat(host)
	if err != nil {
		return "", err
	}
	return fmt.Sprint(info.Size(), info.Mode().IsRegular(), info.ModTime().UnixNano()), nil
}

// Changed says which of the files is gone or has another size or time than
// it had, "" if none is. A change that keeps both isn't seen, and a file that
// has been added is no matter: a bot loaded from l isn't given it.
func (l *Listing) Changed() string {
	for _, name := range slices.Sorted(maps.Keys(l.files)) {
		if now, err := sizeAndTime(l.files[name]); err != nil || now != l.stats[name] {
			what := "its .wasm file"
			if name != "" {
				what = "its data file " + botlabel.Quote(name)
			}
			if errors.Is(err, fs.ErrNotExist) {
				return what + " is gone"
			}
			return what + " has changed"
		}
	}
	return ""
}

// Load is Load of the files listed, and no others.
func (l *Listing) Load(ctx context.Context, name string) (*Module, error) {
	return load(ctx, name, l.path, func() (fs.FS, error) { return l.data, nil })
}

// dataFiles lists a data directory's files once, as the mount a seat is
// given, so the bot reads exactly the files listed and no others.
// The directory may be a link. A link to a file inside it is followed, as reading it would; a link to a folder,
// or anything else that isn't a file or a folder, is an error. The files
// must not change while the module is in use: they are read when read.
func dataFiles(dir string) (arena.Files, error) {
	dir, err := filepath.EvalSymlinks(dir) // the directory itself may be a link
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	files := arena.Files{}
	err = filepath.WalkDir(dir, func(host string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, host)
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			info, err := os.Stat(host)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%s links to something that isn't a file", rel)
			}
		} else if !d.Type().IsRegular() {
			return fmt.Errorf("%s is neither a file nor a folder", rel)
		}
		files[filepath.ToSlash(rel)] = host
		return nil
	})
	return files, err
}

// Start loads the bot for a seat (Seat).
func (m *Module) Start() (*arena.Bot, error) { return Seat(m.prog, m.data) }

// StartSeat loads the bot for a run's seat, in this process: the coach's
// own bot (own) with an optional output sink and decision fuel observer;
// any other keeps its bounded buffer, and diagnostics omit its output and
// error text. Of limits, StartTimeout, DecisionTimeout and MemoryBytes are
// used, zero for a seat's, and the memory is never more than Allowed. A run
// plays bots in processes of their own (package bothelper), which call it.
func (m *Module) StartSeat(own bool, output io.Writer, decisionFuelUsed func(uint64), limits arena.Limits) (*arena.Bot, error) {
	cfg := arena.Config{HideGuestOutput: !own, Limits: limits}
	if own {
		cfg.Output = output
		cfg.DecisionFuelUsed = decisionFuelUsed
	}
	return seatWithin(m.prog, m.data, limits.MemoryBytes, cfg)
}

// Allowed is the memory a copy of m may use at a seat that gives it memory
// bytes (0: all a seat holds): that, or what its data leaves of the seat if
// that is less. The error is a *DataTooLarge if its data leaves nothing.
func (m *Module) Allowed(memory uint64) (uint64, error) {
	size, err := DataBytes(m.data)
	if err != nil {
		return 0, err
	}
	return allowed(memory, size)
}

// CodeBytes is the size of m's compiled code, which each process that runs m
// holds.
func (m *Module) CodeBytes() (uint64, error) { return m.prog.CodeBytes() }

// Parts are what another process of this build needs to seat m
// (FromParts): its sha256, its compiled code and its data files.
func (m *Module) Parts() (sha string, code []byte, files arena.Files, err error) {
	files, _ = m.data.(arena.Files) // Load's
	code, err = m.prog.Serialize()
	return m.prog.SHA256(), code, files, err
}

// FromParts is the Module Parts was asked of. The code is trusted: it is
// machine code.
func FromParts(sha string, code []byte, files arena.Files) (*Module, error) {
	p, err := arena.DeserializeAs(sha, code)
	if err != nil {
		return nil, err
	}
	m := &Module{prog: p}
	if files != nil {
		m.data = files
	}
	return m, nil
}

// Forget drops m's program from those this process keeps (Forget), for a
// check that refused m: a later Load compiles it again.
func (m *Module) Forget() { Forget(m.prog) }
