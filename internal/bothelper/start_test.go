//go:build unix

package bothelper

import (
	"errors"
	"os/exec"
	"syscall"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
)

// Start's error is a refusal of this computer's only if the process's start
// was refused.
func TestARefusedProcess(t *testing.T) {
	// Not parallel: it changes startProcess.
	defer func(was func(*exec.Cmd) error) { startProcess = was }(startProcess)
	m := module(t, "")
	for errno, want := range map[syscall.Errno]bool{syscall.EAGAIN: true, syscall.ENOMEM: true, syscall.ENOENT: false} {
		startProcess = func(*exec.Cmd) error { return errno }
		var hs Helpers
		_, err := hs.Start(m, Options{})
		hs.Close()
		if !errors.As(err, new(*StartError)) || !errors.Is(err, errno) || arena.Refused(err) != want {
			t.Errorf("%v: %v, refused %t", errno, err, arena.Refused(err))
		}
	}
}
