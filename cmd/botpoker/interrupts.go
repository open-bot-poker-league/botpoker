package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/play"
)

const handNotice = "Ctrl-C received. Stopping after this hand."
const interruptNotice = "Ctrl-C received. Stopping."

// Let a quick exit speak for itself, while leaving most of the one-second
// acknowledgment budget for scheduling and writing to the terminal.
const interruptNoticeDelay = 100 * time.Millisecond

// quitNow ends the command at the second signal. What is saved stays.
var quitNow = func() { os.Exit(exitInterrupted) }

// interrupts cancels on Ctrl-C. A second signal quits at once. League
// commands also catch SIGTERM. A delayed notice is only for Ctrl-C, and
// neither cancellation nor the second signal waits for stderr.
func interrupts(stderr io.Writer, league bool) (context.Context, func()) {
	sig := make(chan os.Signal, 2)
	if league {
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	} else {
		signal.Notify(sig, os.Interrupt)
	}
	return handleInterrupts(stderr, sig, quitNow)
}

// handleInterrupts owns sig. Keep listening until even a blocked notice
// has returned, then drain signals already delivered before unregistering.
func handleInterrupts(stderr io.Writer, sig chan os.Signal, quit func()) (context.Context, func()) {
	tracked, playing := play.TrackTables(context.Background())
	ctx, cancel := context.WithCancel(tracked)
	notice := make(chan string, 1)
	done, printed, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		s, ok := <-sig
		if !ok {
			return
		}
		text := interruptNotice
		if playing() {
			text = handNotice
		}
		cancel()
		if s == os.Interrupt && stderr != nil {
			notice <- text
		}
		if _, ok := <-sig; ok {
			quit()
		}
	}()
	go func() {
		defer close(printed)
		var text string
		select {
		case <-done:
			return
		case text = <-notice:
		}
		timer := time.NewTimer(interruptNoticeDelay)
		defer timer.Stop()
		select {
		case <-done:
			return
		case <-timer.C:
		}
		select {
		case <-done:
			return
		default:
			fmt.Fprintln(stderr, text)
		}
	}()
	return ctx, sync.OnceFunc(func() {
		close(done)
		cancel()
		<-printed
		signal.Stop(sig) // no more sends; closing preserves queued signals
		close(sig)
		<-exited
	})
}
