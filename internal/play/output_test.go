package play

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

func speakingSeat(t *testing.T, mode string) Seat {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mode"), []byte(mode), 0600); err != nil {
		t.Fatal(err)
	}
	return Seat{Label: mode, Fingerprint: fp(mode), WasmPath: wasm(t, "./testdata/speaks"), DataDir: dir}
}

// own is s as one of the coach's own bots.
func own(s Seat) Seat {
	s.Own = true
	return s
}

func TestRunOnlyStreamsChallengerOutput(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[0], seats[1] = own(speakingSeat(t, "mine")), speakingSeat(t, "rival")
	dir := t.TempDir()
	var log bytes.Buffer
	opts := Options{Hands: 4, Seed: 7, OutputDir: dir, Log: &log}
	result, err := playAt(t, filepath.Join(dir, "s.sqlite"), t.Context(), [][]Seat{seats, seats}, opts, nil)
	if err != nil || result.Hands != 4 {
		t.Fatalf("%d hands: %v", result.Hands, err)
	}
	for _, name := range []string{"output-table1.txt", "output-table2.txt"} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		want := "startup mine\ndecision mine " + strings.Repeat("x", 70<<10) + "\ndecision stderr mine\n"
		if string(got) != want {
			t.Errorf("%s: got %d bytes, want %d", name, len(got), len(want))
		}
	}
	if strings.Contains(log.String(), "startup rival") || strings.Contains(log.String(), "decision stderr rival") {
		t.Fatal(log.String())
	}
	// A second writer must not overwrite a prior run's file.
	if _, err := playAt(t, filepath.Join(dir, "2.sqlite"), t.Context(), one(seats), opts, nil); !errors.Is(err, ErrLocal) || !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing file: %v", err)
	}
}

func TestOpponentFaultDoesNotQuoteOutput(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[1] = speakingSeat(t, "abort")
	if err := Check(t.Context(), seats[1]); !errors.Is(err, ErrBot) || strings.Contains(err.Error(), "private marker") {
		t.Fatalf("preflight: %v", err)
	}
	dir := t.TempDir()
	var log bytes.Buffer
	_, err := playAt(t, filepath.Join(dir, "hands.sqlite"), t.Context(), one(seats), Options{Hands: 1, Seed: 7, OutputDir: dir, Log: &log}, nil)
	if !errors.Is(err, ErrBot) || strings.Contains(err.Error()+log.String(), "private marker") {
		t.Fatalf("%v; log: %s", err, &log)
	}
}

func TestOpponentErrorReplyDoesNotReachRunLog(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[1] = speakingSeat(t, "panic")
	dir := t.TempDir()
	var log bytes.Buffer
	result, err := playAt(t, filepath.Join(dir, "hands.sqlite"), t.Context(), one(seats), Options{Hands: 4, Seed: 7, OutputDir: dir, Log: &log}, nil)
	if err != nil || result.Hands != 4 || result.Stopped != "" {
		t.Fatalf("result: %+v; %v", result, err)
	}
	if !strings.Contains(log.String(), "panic: returned an error or an illegal move") || strings.Contains(log.String(), "private decision marker") {
		t.Fatalf("log: %s", &log)
	}
	s := speakingSeat(t, "start-error")
	if err := Check(t.Context(), s); !errors.Is(err, ErrBot) || !strings.Contains(err.Error(), "bot returned an error") || strings.Contains(err.Error(), "private startup marker") {
		t.Fatalf("opponent preflight: %v", err)
	}
}

// Every one of the coach's bots at a table writes its own file, named by
// its seat when there are several; the pool's bots write none, wherever
// they sit, and their output reaches neither a file nor the run log.
func TestEveryOwnBotStreamsItsOutput(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[0], seats[2], seats[4] = own(speakingSeat(t, "mine")), own(speakingSeat(t, "second")), speakingSeat(t, "rival")
	dir := t.TempDir()
	var log bytes.Buffer
	result, err := playAt(t, filepath.Join(dir, "hands.sqlite"), t.Context(), one(seats), Options{Hands: 4, Seed: 7, OutputDir: dir, Log: &log}, nil)
	if err != nil || result.Hands != 4 {
		t.Fatalf("%d hands: %v", result.Hands, err)
	}
	for name, mode := range map[string]string{"output-table1-seat1.txt": "mine", "output-table1-seat3.txt": "second"} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		want := "startup " + mode + "\ndecision " + mode + " " + strings.Repeat("x", 70<<10) + "\ndecision stderr " + mode + "\n"
		if string(got) != want {
			t.Errorf("%s: got %d bytes, want %d", name, len(got), len(want))
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var outputs []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "output-") {
			outputs = append(outputs, e.Name())
		}
	}
	if len(outputs) != 2 {
		t.Errorf("output files %v, want only seats 1 and 3", outputs)
	}
	if got := log.String(); strings.Count(got, "wrote while it loaded") != 2 || strings.Contains(got, "startup rival") {
		t.Errorf("run log:\n%s", got)
	}
}

// A bot of the coach's that fails to start shows its error in full, at
// the check before a run as at the table; another's does not.
func TestOwnBotsErrorIsShownInFull(t *testing.T) {
	t.Parallel()
	s := speakingSeat(t, "start-error")
	if err := Check(t.Context(), own(s)); !errors.Is(err, ErrBot) || !strings.Contains(err.Error(), "private startup marker") {
		t.Fatalf("own preflight: %v", err)
	}
	if err := Check(t.Context(), s); !errors.Is(err, ErrBot) || strings.Contains(err.Error(), "private startup marker") {
		t.Fatalf("pool preflight: %v", err)
	}
	seats := perches(t, "")
	seats[3] = own(speakingSeat(t, "panic"))
	var log bytes.Buffer
	if _, err := playAt(t, filepath.Join(t.TempDir(), "hands.sqlite"), t.Context(), one(seats), Options{Hands: 4, Seed: 7, Log: &log}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "private decision marker") {
		t.Fatalf("log: %s", &log)
	}
}

type failAfterStartup struct {
	*os.File
	remaining int
	err       error
}

func (f *failAfterStartup) Write(p []byte) (int, error) {
	if len(p) > f.remaining {
		return 0, &os.PathError{Op: "write", Path: f.Name(), Err: f.err}
	}
	f.remaining -= len(p)
	return f.File.Write(p)
}

func TestRunOutputWriteFailureIsLocal(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[0] = own(speakingSeat(t, "mine"))
	dir := t.TempDir()
	outFile := filepath.Join(dir, "output-table1.txt")
	const startup = "startup mine\n"
	failure := errors.New("simulated output write failure")
	opts := Options{Hands: 4, Seed: 7, OutputDir: dir}
	result, err := playAt(t, filepath.Join(dir, "s.sqlite"), t.Context(), one(seats), opts, func(path string) (io.WriteCloser, error) {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		return &failAfterStartup{File: f, remaining: len(startup), err: failure}, nil
	})
	if !errors.Is(err, ErrLocal) || errors.Is(err, ErrBot) || !errors.Is(err, failure) || strings.Count(err.Error(), outFile) != 1 || result.Hands != 0 || len(result.Seats) != 0 {
		t.Fatalf("result: %+v; %v", result, err)
	}
	if got, err := os.ReadFile(outFile); err != nil || string(got) != startup {
		t.Fatalf("partial output: %q; %v", got, err)
	}
}

// closeProbe writes normally but can report a failure when closing the sink.
type closeProbe struct {
	bytes.Buffer
	closes int
	err    error
}

func (p *closeProbe) Close() error {
	p.closes++
	return p.err
}

func TestRunOutputCloseFailureIsLocal(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[0], seats[1] = own(speakingSeat(t, "mine")), own(speakingSeat(t, "second"))
	failure := errors.New("simulated output close failure")
	sinks := map[string]*closeProbe{
		"output-table1-seat1.txt": {err: failure},
		"output-table1-seat2.txt": {},
	}
	dir := t.TempDir()
	opts := Options{Hands: 4, Seed: 7, OutputDir: dir}
	result, err := playAt(t, filepath.Join(dir, "s.sqlite"), t.Context(), one(seats), opts, func(path string) (io.WriteCloser, error) {
		sink := sinks[filepath.Base(path)]
		if sink == nil {
			t.Fatalf("unexpected output path %s", path)
		}
		return sink, nil
	})
	if !errors.Is(err, ErrLocal) || errors.Is(err, ErrBot) || !errors.Is(err, failure) || len(result.Tables) != 0 || len(result.Seats) != 0 || result.Hands != 0 {
		t.Fatalf("result: %+v; %v", result, err)
	}
	for name, sink := range sinks {
		if sink.closes != 1 || !strings.Contains(sink.String(), "decision stderr ") {
			t.Errorf("%s: closed %d times, captured %d bytes (want one close and decision output)", name, sink.closes, sink.Len())
		}
	}
}

type outputProbe struct {
	bytes.Buffer
	fail error
}

func (o *outputProbe) Write(p []byte) (int, error) {
	if o.fail != nil {
		return 0, o.fail
	}
	return o.Buffer.Write(p)
}

func TestOutputSinkRunsDuringGuestCalls(t *testing.T) {
	t.Parallel()
	seat := speakingSeat(t, "mine")
	m, err := session.Load(t.Context(), seat.Label, seat.WasmPath, seat.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	out := &outputProbe{}
	bot, err := m.StartSeat(true, out, nil, arena.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer bot.Close()
	if out.String() != "startup mine\n" {
		t.Fatalf("before first decision: %q", out.String())
	}
	out.fail = errors.New("simulated write failure")
	bot.Act(sdk.State{Hand: 1, Seats: make([]sdk.SeatState, Seats), Legal: sdk.Legal{Check: true}})
	if !errors.Is(bot.OutputError(), out.fail) || bot.Fault() != nil {
		t.Fatalf("sink error %v, guest fault %v", bot.OutputError(), bot.Fault())
	}
}

func TestRunOutputBudgetAcrossFilesAndResume(t *testing.T) {
	for _, before := range []int64{0, 6, 8, 9} {
		t.Run(fmt.Sprint(before), func(t *testing.T) {
			dir := t.TempDir()
			old := filepath.Join(dir, "output-table1.txt")
			if err := os.WriteFile(old, bytes.Repeat([]byte("a"), int(before)), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "run.log"), []byte("not counted"), 0600); err != nil {
				t.Fatal(err)
			}
			var warnings atomic.Int32
			budget, err := newOutputBudget(dir, 8, func() { warnings.Add(1) })
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			var files []string
			for i := range 4 {
				name := filepath.Join(dir, OutputFile(i+1, 0, []Seat{{Own: true}}))
				files = append(files, name)
				out, err := openMore(name)
				if err != nil {
					t.Fatal(err)
				}
				wg.Go(func() {
					defer out.Close()
					w := &budgetOutput{out, budget}
					for range 3 {
						if n, err := io.WriteString(w, "x"); n != 1 || err != nil {
							t.Errorf("%d: %v", n, err)
						}
					}
				})
			}
			wg.Wait()
			var total int64
			for _, name := range files {
				info, err := os.Stat(name)
				if err != nil {
					t.Fatal(err)
				}
				total += info.Size()
			}
			if total != max(8, before) || warnings.Load() != 1 {
				t.Fatalf("saved %d, warnings %d", total, warnings.Load())
			}
		})
	}
}

func TestRunOutputBudgetBoundary(t *testing.T) {
	var sink closeProbe
	var warnings int
	b, err := newOutputBudget(t.TempDir(), 3, func() { warnings++ })
	if err != nil {
		t.Fatal(err)
	}
	w := &budgetOutput{&sink, b}
	for _, text := range []string{"ab", "c", "d"} {
		if n, err := io.WriteString(w, text); err != nil || n != len(text) {
			t.Fatalf("%q: %d %v", text, n, err)
		}
		if text == "ab" && warnings != 0 {
			t.Fatal("warned too early")
		}
	}
	if sink.String() != "abc" || warnings != 1 {
		t.Fatalf("%q, warnings %d", sink.String(), warnings)
	}
}

func TestRunOutputBudgetDoesNotChangePlay(t *testing.T) {
	t.Parallel()
	seats := perches(t, "")
	seats[0] = own(speakingSeat(t, "mine"))
	var digests []string
	var previous Result
	for _, capped := range []bool{false, true} {
		dir := t.TempDir()
		var log bytes.Buffer
		opts := Options{Hands: 4, Seed: 7, OutputDir: dir, Log: &log}
		var open openOutput
		if capped {
			budget, err := newOutputBudget(dir, 3, func() {})
			if err != nil {
				t.Fatal(err)
			}
			open = func(path string) (io.WriteCloser, error) {
				f, err := openNew(path)
				if err != nil {
					return nil, err
				}
				return &budgetOutput{f, budget}, nil
			}
		}
		got, err := playAt(t, filepath.Join(dir, "s.sqlite"), t.Context(), one(seats), opts, open)
		if err != nil || got.Hands != 4 || len(got.Tables) != 1 {
			t.Fatalf("%d hands: %v", got.Hands, err)
		}
		digests = append(digests, got.Tables[0].Digest)
		if capped && (!reflect.DeepEqual(previous.Seats, got.Seats) || !reflect.DeepEqual(previous.Fuel, got.Fuel) || !reflect.DeepEqual(previous.Tables[0].Nets, got.Tables[0].Nets) || digests[0] != digests[1]) {
			t.Fatal("play changed with the cap")
		}
		previous = got
		info, err := os.Stat(filepath.Join(dir, "output-table1.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if capped && info.Size() != 3 || !capped && info.Size() < 70<<10 {
			t.Fatalf("capped %v: %d bytes", capped, info.Size())
		}
	}
}
