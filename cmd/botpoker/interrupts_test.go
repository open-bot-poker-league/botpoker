package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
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
