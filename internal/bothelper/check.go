package bothelper

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/credentials"
	"github.com/open-bot-poker-league/botpoker/internal/session"
)

// checks is env's value for a Check's process.
const checks = "check"

// Check is a process that runs a bot for the checks before it is published.
// Nothing of the bot runs in the process that started it, which has the
// coach's token. Its methods are for one goroutine.
type Check struct {
	ctx    context.Context
	cmd    *exec.Cmd
	in     io.WriteCloser
	enc    *gob.Encoder
	dec    *gob.Decoder
	stderr said
	ended  bool
}

// checkBot is the bot to check: the first thing a Check's process is sent.
type checkBot struct {
	SHA  string
	Code []byte // the compiled module
}

// checkAsk asks for the hands (session.Measure's arguments), or else only for
// the ABI (session.CheckABI).
type checkAsk struct {
	Hands            bool
	Fingerprint, Dir string
}

// checkReply is the answer to a checkAsk.
type checkReply struct {
	Fault       *arena.Fault        // the ABI's
	Measurement session.Measurement // the hands'
	Why         string
	Refused     string // a *session.Refused's reason
	NoMemory    *session.NoMemory
	Err         string // any other error
	NotExist    bool   // whether it is an fs.ErrNotExist
}

// NewCheck starts a Check of p. ctx's end kills it, whatever the bot is
// doing, and each call then returns ctx's error.
func NewCheck(ctx context.Context, p *arena.Program) (*Check, error) {
	if !served.Load() {
		return nil, errNotServed
	}
	code, err := p.Serialize()
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	c := &Check{ctx: ctx, cmd: exec.CommandContext(ctx, self)}
	c.cmd.Env = append(credentials.ChildEnv(), env+"="+checks)
	c.cmd.SysProcAttr = apart()
	c.cmd.Stderr = &c.stderr
	c.cmd.WaitDelay = time.Second
	if c.in, err = c.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	out, err := c.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := c.cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &os.PathError{Op: "start", Path: "a process for the bot", Err: err}
	}
	tie(c.cmd.Process)
	c.enc, c.dec = gob.NewEncoder(c.in), gob.NewDecoder(out)
	c.enc.Encode(checkBot{p.SHA256(), code}) // if it fails the process has died, which the first call says
	return c, nil
}

// ABI is session.CheckABI's fault.
func (c *Check) ABI() (*arena.Fault, error) {
	r, err := c.ask(checkAsk{})
	return r.Fault, err
}

// Measure is session.Measure.
func (c *Check) Measure(fingerprint, dataDir string) (session.Measurement, string, error) {
	r, err := c.ask(checkAsk{Hands: true, Fingerprint: fingerprint, Dir: dataDir})
	return r.Measurement, r.Why, err
}

func (c *Check) ask(a checkAsk) (r checkReply, err error) {
	if c.ended {
		return r, errors.New("the process checking the bot has ended")
	}
	if err = c.enc.Encode(a); err == nil {
		err = c.dec.Decode(&r)
	}
	switch {
	case c.ctx.Err() != nil:
		c.Close()
		return checkReply{}, c.ctx.Err()
	case err != nil:
		c.Close()
		_, how := ended(c.cmd.ProcessState, c.stderr.String())
		if how == unfed {
			return checkReply{}, &session.NoMemory{}
		}
		return checkReply{}, fmt.Errorf("the check could not be finished: %s", how)
	case r.Refused != "":
		return r, &session.Refused{Reason: r.Refused}
	case r.NoMemory != nil:
		return r, r.NoMemory
	case r.Err != "":
		return r, &checkError{r.Err, r.NotExist}
	}
	return r, nil
}

// checkError is an error from a Check's process, in its words.
type checkError struct {
	text     string
	notExist bool
}

func (e *checkError) Error() string        { return e.text }
func (e *checkError) Is(target error) bool { return e.notExist && target == fs.ErrNotExist }

// Close ends the process and waits for it. A second time changes nothing.
func (c *Check) Close() {
	if c.ended {
		return
	}
	c.ended = true
	c.in.Close()
	c.cmd.Wait()
}

// ---- in the check's process

// serveCheck answers a Check's calls, one after another. It ends as its input
// does, also in the middle of one: the program that asked is gone.
func serveCheck(in io.Reader, w io.Writer) error {
	dec, enc := gob.NewDecoder(in), gob.NewEncoder(w)
	var b checkBot
	if err := dec.Decode(&b); err != nil {
		return err
	}
	p, err := arena.DeserializeAs(b.SHA, b.Code)
	if err != nil {
		return err
	}
	asks := make(chan checkAsk)
	go func() {
		for {
			var a checkAsk
			if err := dec.Decode(&a); err == io.EOF {
				os.Exit(0)
			} else if err != nil {
				fmt.Fprintln(os.Stderr, "bothelper:", err)
				os.Exit(exitProtocol)
			}
			asks <- a
		}
	}()
	for a := range asks {
		var r checkReply
		var err error
		if a.Hands {
			r.Measurement, r.Why, err = session.Measure(context.Background(), p, a.Fingerprint, a.Dir)
		} else {
			r.Fault, err = session.CheckABI(p)
		}
		var refused *session.Refused
		if errors.As(err, &refused) {
			r.Refused = refused.Reason
		} else if errors.As(err, &r.NoMemory) {
		} else if err != nil {
			r.Err, r.NotExist = err.Error(), errors.Is(err, fs.ErrNotExist)
		}
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return nil
}
