package arena

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

const importWrite = `(import "wasi_snapshot_preview1" "fd_write" (func $fd_write (param i32 i32 i32 i32) (result i32)))`

// The engine looks at a deadline only where a bot's code loops or enters a
// function. Host calls in a row, with neither between them, are stopped too.
func TestHostCallsInARowMeetTheDeadline(t *testing.T) {
	// 40 GB of new lines, which cost far more time than fuel.
	act := `(drop (memory.grow (i32.const 256))) (memory.fill (i32.const 0x1000) (i32.const 10) (i32.const 0x1000000))
		(i32.store (i32.const 0) (i32.const 0x1000)) (i32.store (i32.const 4) (i32.const 0x1000000))` +
		strings.Repeat(`(drop (call $fd_write (i32.const 1) (i32.const 0) (i32.const 1) (i32.const 8)))`, 2400) + checkReply
	p, err := Compile(watModule(t, 2, 0, act, importWrite))
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Start(Config{Limits: Limits{DecisionFuel: 1e12, DecisionTimeout: 50 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	from := time.Now()
	if _, err := ringTable(b, 1, 1); err != nil {
		t.Fatal(err)
	}
	if f := b.Report().Fault; f == nil || f.Kind != FaultDeadline || f.Cause != (Cause{Kind: FaultDeadline}) {
		t.Errorf("after %v: %+v", time.Since(from), f)
	}
}

// Random bytes have no short answer, so a long draw looks at the deadline as
// it goes, and is the same stream as short ones.
func TestALongDrawOfRandomBytes(t *testing.T) {
	const n = 2*maxIO + 13
	s := newSandbox(nil, Limits{})
	s.until = epochSeen.Load() + 1<<40
	got, want := make([]byte, n), make([]byte, n)
	if trap := s.random(got); trap != nil {
		t.Fatal(trap)
	}
	newSandbox(nil, Limits{}).rng.Read(want)
	if !bytes.Equal(got, want) {
		t.Error("another stream than one draw's")
	}
	s.until = 0
	clear(got)
	if trap := s.random(got); trap == nil || !s.late || !bytes.Equal(got, make([]byte, n)) {
		t.Errorf("past the deadline: %v, late %v", trap, s.late)
	}
}

// A write moves at most maxIO bytes, however many buffers hold them, and
// says so: a bot that writes more comes back with the rest.
func TestAWriteIsCutShort(t *testing.T) {
	// Two buffers, the second cut: 16 MiB less 4, then 100. The reply is an
	// error of as many bytes as were written over maxIO less 5: the memory's
	// first, a buffer's address and the start of its size.
	act := fmt.Sprintf(`(drop (memory.grow (i32.const 300)))
		(i32.store (i32.const 0) (i32.const 0x1000)) (i32.store (i32.const 4) (i32.const %d))
		(i32.store (i32.const 8) (i32.const 0x2000)) (i32.store (i32.const 12) (i32.const 100))
		(drop (call $fd_write (i32.const 1) (i32.const 0) (i32.const 2) (i32.const 16)))
		(i64.or (i64.const 0x8000000000000000) (i64.extend_i32_u (i32.sub (i32.load (i32.const 16)) (i32.const %d))))`, maxIO-4, maxIO-5)
	p, err := Compile(watModule(t, 2, 0, act, importWrite))
	if err != nil {
		t.Fatal(err)
	}
	var out counter
	b, err := p.Start(Config{Output: &out})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := ringTable(b, 1, 1); err != nil {
		t.Fatal(err)
	}
	r := b.Report()
	if n := int64(r.Decisions) * maxIO; r.Decisions == 0 || r.Fault != nil || r.OutputBytes != n || int64(out) != n || r.Fuel < uint64(n) {
		t.Errorf("%d decisions, %d bytes counted, %d given out, %v", r.Decisions, r.OutputBytes, out, r.Fault)
	}
	if r.Errors != r.Decisions || !strings.HasSuffix(r.FirstError, `): \x00\x10\x00\x00\xfc`) {
		t.Errorf("%d errors, %q", r.Errors, r.FirstError)
	}
}

// A line is followed across writes, and no more than its start is kept.
func TestLastWordsOfALongLine(t *testing.T) {
	s := newSandbox(nil, Limits{})
	for _, w := range []string{"hello\npan", "ic: " + strings.Repeat("a", 2*maxLine), strings.Repeat("b", 2*maxLine), "\nmore\n" + strings.Repeat("c", 2*maxLine)} {
		s.scanLines([]byte(w))
		if len(s.line) > maxLine {
			t.Errorf("%d bytes of a line kept", len(s.line))
		}
	}
	if want := "panic: " + strings.Repeat("a", maxLine-len("panic: ")); s.lastWords != want {
		t.Errorf("last words %q", s.lastWords)
	}
}

type counter int64

func (c *counter) Write(p []byte) (int, error) {
	*c += counter(len(p))
	return len(p), nil
}
