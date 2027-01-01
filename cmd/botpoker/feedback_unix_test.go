//go:build unix

package main

import (
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A FIFO, or a device, as a run's results.json is refused at once, with
// nothing sent: feedback never waits on one for a writer, nor reads one
// without end.
func TestFeedbackRunThatIsNoFile(t *testing.T) {
	t.Parallel()
	f, home, env := feedbackSetup(t, http.StatusCreated)
	results := filepath.Join(home, "runs", feedbackRun, "results.json")
	for _, put := range []func() error{
		func() error { return syscall.Mkfifo(results, 0o600) },
		func() error { return os.Symlink("/dev/zero", results) },
	} {
		if err := os.Remove(results); err != nil {
			t.Fatal(err)
		}
		if err := put(); err != nil {
			t.Fatal(err)
		}
		type ran struct {
			code      int
			out, errw string
		}
		done := make(chan ran, 1)
		go func() {
			code, out, errw := env.botpoker("feedback", "hi", "--run", feedbackRun)
			done <- ran{code, out, errw}
		}()
		select {
		case r := <-done:
			if r.code != exitLocal || r.out != "" || r.errw != "botpoker feedback: "+results+" is not a file: not a run's results\n" {
				t.Errorf("exit %d, %q, %q", r.code, r.out, r.errw)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("feedback still waiting after 10 s")
		}
	}
	if len(f.bodies) != 0 {
		t.Fatalf("%d sent", len(f.bodies))
	}
}
