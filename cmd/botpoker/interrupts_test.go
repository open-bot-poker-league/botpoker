package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/report"
)

func TestPlayAcknowledgesCtrlCBeforeReturning(t *testing.T) {
	canPressCtrlC(t)
	// Each of these bots makes an illegal move on its first turn, which is
	// logged at once: a sign of play long before the count of 1,000 hands.
	path := bots(t)["illegal"]
	const hands = "6000"
	s, mine, _, env := leagueOf(t, path)
	s.tables, s.hands = 1, 6000
	_, tableMine, _, tableEnv := leagueOf(t, path)
	_, _, starterEnv := starterOf(t, path, 5)

	for _, tc := range []struct {
		env  testEnv
		args []string
	}{
		{env, []string{"league", mine.wasm, "--data", mine.data}},
		{env, []string{"resume"}}, // uses the interrupted session above
		{tableEnv, []string{"table", tableMine.wasm, "--data", tableMine.data, "--hands", hands}},
		{starterEnv, []string{"starter", path, "--hands", hands}},
	} {
		t.Run(tc.args[0], func(t *testing.T) {
			var out, stderr bytes.Buffer
			var pressed time.Time
			notice := make(chan time.Time, 1)
			log := writeFunc(func(p []byte) {
				line := string(p)
				stderr.Write(p)
				if strings.HasPrefix(line, "table ") && strings.Contains(line, ", hand ") && pressed.IsZero() {
					pressed = time.Now()
					pressCtrlC()
				}
				if line == handNotice+"\n" {
					select {
					case notice <- time.Now():
					default:
					}
				}
			})
			original := writeViews
			t.Cleanup(func() { writeViews = original })
			var saved report.Results
			var acknowledged time.Time
			writeViews = func(_ context.Context, r report.Results, _ string, _ bool) (*report.Views, error) {
				// Hold the command open after actual play is interrupted so a
				// fast exit cannot stand in for the in-progress notice.
				saved = r
				if !pressed.IsZero() {
					select {
					case acknowledged = <-notice:
					case <-time.After(time.Until(pressed.Add(time.Second))):
					}
				}
				return nil, nil
			}
			code := run(tc.env.getenv, append(tc.args, "--json"), &out, log)
			if pressed.IsZero() || acknowledged.IsZero() || acknowledged.Sub(pressed) > time.Second {
				t.Fatalf("exit %d: no stderr acknowledgment within 1s of interrupt during play (stdout %q, stderr %q)", code, out.String(), stderr.String())
			}
			handsSaved := saved.Hands
			for _, tb := range saved.Tables {
				handsSaved += tb.Saved // incomplete league tables are saved, not scored
			}
			if code != exitInterrupted || !json.Valid(out.Bytes()) || strings.Count(stderr.String(), handNotice) != 1 || saved.Stopped != "cancelled" || handsSaved < 1 || handsSaved >= 6000 {
				t.Fatalf("exit %d, stopped %q, saved %d hands (stdout %q, stderr %q)", code, saved.Stopped, handsSaved, out.String(), stderr.String())
			}
			t.Logf("acknowledged on stderr after %s, before the command returned; saved %d hands", acknowledged.Sub(pressed).Round(time.Millisecond), handsSaved)
		})
	}
}

// After Ctrl-C each table under way is listed with the hands that resume goes on
// from: those in its log, which resume replays before it deals the next one.
func TestCtrlCNamesTheHandsSaved(t *testing.T) {
	canPressCtrlC(t)
	s, mine, home, env := leagueOf(t, must(smallBot()))
	s.tables, s.hands = 2, 6000
	x := &sessionTest{t, s, mine, home, env}
	before := map[int]int{}
	for _, args := range [][]string{{"league", mine.wasm, "--data", mine.data}, {"resume"}} {
		var once sync.Once
		var said strings.Builder
		code := run(env.getenv, args, writeFunc(func(b []byte) {
			said.Write(b)
			if strings.Contains(string(b), ",000 hands  ") { // the count that play logs at every 1,000
				once.Do(pressCtrlC)
			}
		}), io.Discard)
		text := said.String()
		if code != exitInterrupted {
			t.Fatalf("%s: exit %d:\n%s", args[0], code, text)
		}
		all := 0
		for n := 1; n <= s.tables; n++ {
			saved := countRows(t, x.file(), fmt.Sprintf("SELECT count(*) FROM events WHERE table_no = %d AND line LIKE 'hand %%'", n))
			if saved < before[n] || saved >= s.hands {
				t.Fatalf("%s: table %d has %d hands in its log, %d before", args[0], n, saved, before[n])
			}
			before[n] = saved
			all += saved
			want := fmt.Sprintf("\nTable %d, %s hands saved, not uploaded (%d still to play): ", n, thousands(saved), s.hands-saved)
			switch saved {
			case 0:
				want = fmt.Sprintf("\nTable %d, no hands saved yet, not uploaded (still to play): ", n)
			case 1:
				want = fmt.Sprintf("\nTable %d, 1 hand saved, not uploaded (%d still to play): ", n, s.hands-1)
			}
			t.Logf("%s: %q", args[0], want)
			if !strings.Contains(text, want) {
				t.Errorf("%s doesn't say %q:\n%s", args[0], want, text)
			}
		}
		if all < 900 { // a hand that just ended may not be saved yet as the count is logged
			t.Errorf("%s: only %d hands are saved:\n%s", args[0], all, text)
		}
	}
	// Once the session is closed there is nothing left to play at them.
	var words []string
	for n := 1; n <= s.tables; n++ {
		if before[n] > 1 {
			words = append(words, fmt.Sprintf("\nTable %d, %s hands saved, not uploaded (the session closed without it): ", n, thousands(before[n])))
		}
	}
	t.Logf("abandon: %q", words)
	x.want(exitOK, "abandon", words...)
}

func TestFastInterruptExitDoesNotPrintPendingNotice(t *testing.T) {
	canPressCtrlC(t)
	var stderr bytes.Buffer
	ctx, stop := interrupts(&stderr, false)
	defer stop()
	pressCtrlC()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("the first interrupt did not cancel")
	}
	stop()
	if stderr.Len() != 0 {
		t.Fatalf("extra notice on a fast exit: %q", stderr.String())
	}
}

func TestSecondInterruptDoesNotWaitForTheNotice(t *testing.T) {
	for _, league := range []bool{false, true} {
		checkSecondInterrupt(t, league)
	}
}

func checkSecondInterrupt(t *testing.T, league bool) {
	canPressCtrlC(t)
	quit, writing, unblock := make(chan struct{}), make(chan struct{}), make(chan struct{})
	saved := quitNow
	defer func() { quitNow = saved }()
	quitNow = func() { close(quit) }
	ctx, stop := interrupts(writeFunc(func([]byte) {
		close(writing)
		<-unblock
	}), league)
	defer stop()
	defer close(unblock)
	pressCtrlC()
	select {
	case <-writing:
	case <-time.After(time.Second):
		t.Fatal("the first interrupt did not reach stderr")
	}
	if ctx.Err() == nil {
		t.Fatal("the first interrupt did not cancel while stderr was blocked")
	}
	pressCtrlC()
	select {
	case <-quit:
	case <-time.After(time.Second):
		t.Fatal("the second interrupt waited for stderr")
	}
}

func TestSecondInterruptDuringStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sig := make(chan os.Signal, 2)
		writing, unblock := make(chan struct{}), make(chan struct{})
		quit, stopped := make(chan struct{}), make(chan struct{})
		_, stop := handleInterrupts(writeFunc(func([]byte) {
			close(writing)
			<-unblock
		}), sig, func() { close(quit) })
		sig <- os.Interrupt
		<-writing
		go func() { stop(); close(stopped) }()
		synctest.Wait() // stop is waiting for the writer
		select {
		case <-stopped:
			t.Error("stop returned while the notice was still being written")
		default:
		}
		sig <- os.Interrupt
		synctest.Wait()
		select {
		case <-quit:
		default:
			t.Error("second interrupt lost while stop waited for stderr")
		}
		close(unblock)
		<-stopped
	})
}

func TestSecondInterruptQueuedAtStop(t *testing.T) {
	// Both signals have already been delivered. Don't wait for either
	// to be handled before starting cleanup.
	sig := make(chan os.Signal, 2)
	sig <- os.Interrupt
	sig <- os.Interrupt
	quit := make(chan struct{})
	_, stop := handleInterrupts(nil, sig, func() { close(quit) })
	stop()
	select {
	case <-quit:
	default:
		t.Fatal("cleanup discarded the queued second interrupt")
	}
}

// In each command a second Ctrl-C ends the process at once, whatever the
// command does then: here it is stuck in writing its log.
func TestSecondCtrlCEndsEachCommand(t *testing.T) {
	canPressCtrlC(t)
	saved := quitNow
	t.Cleanup(func() { quitNow = saved })
	six := bots(t)["six"]
	_, _, starterEnv := starterOf(t, six, 6)
	_, mine, _, env := leagueOf(t, must(smallBot()))
	_, _, publishEnv := setup(t)
	for _, c := range []struct {
		env  testEnv
		args []string
	}{
		{starterEnv, []string{"starter", six, "--hands", "6000"}},
		{env, []string{"table", mine.wasm, "--data", mine.data, "--hands", "6000"}},
		{env, []string{"league", mine.wasm, "--data", mine.data}},
		{env, []string{"resume"}}, // the session just interrupted
		{publishEnv, []string{"publish", six, "--name", "Six", "--version", "1.0.0"}},
	} {
		t.Run(c.args[0], func(t *testing.T) {
			quit := make(chan struct{})
			quitNow = sync.OnceFunc(func() { close(quit) })
			var once sync.Once
			ended := false
			var out bytes.Buffer
			log := writeFunc(func(b []byte) {
				once.Do(func() {
					// Two signals at once can arrive as one, so it is pressed until it ends.
					for range 500 {
						pressCtrlC()
						select {
						case <-quit:
							ended = true
							return
						case <-time.After(10 * time.Millisecond):
						}
					}
				})
			})
			code := run(c.env.getenv, c.args, writeFunc(func(b []byte) { out.Write(b); log.Write(b) }), log)
			if !ended {
				t.Errorf("the second Ctrl-C didn't end it: exit %d: %s", code, &out)
			}
		})
	}
}

// The notice answers a key: SIGTERM, which no one pressed, gets none, however
// long the command takes to stop.
func TestOnlyCtrlCGetsTheNotice(t *testing.T) {
	for s, want := range map[os.Signal]string{os.Interrupt: interruptNotice + "\n", syscall.SIGTERM: ""} {
		synctest.Test(t, func(t *testing.T) {
			var stderr bytes.Buffer
			sig := make(chan os.Signal, 2)
			ctx, stop := handleInterrupts(&stderr, sig, func() { t.Error("one signal ended the process") })
			sig <- s
			time.Sleep(time.Minute)
			if ctx.Err() == nil {
				t.Errorf("%v didn't cancel", s)
			}
			stop()
			if stderr.String() != want {
				t.Errorf("%v: said %q, want %q", s, stderr.String(), want)
			}
		})
	}
}
