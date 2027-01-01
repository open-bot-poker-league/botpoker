package testchild

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"time"
)

// Start runs the server that command makes for a port of 127.0.0.1, and gives
// back its URL and how to stop it, once the server has printed a line that ends
// in ready and that URL. It must print that line only when it has the port, as
// the versions of the two emulators that these tests were written with do
// (Firestore 1.22.0, fake-gcs-server 1.56.1): look again at a newer one.
//
// The port was free a moment before, but another test's server can take it
// while this one starts. So no answer from the port counts, not even the right
// one: a second emulator gives it too. A server that finds its port taken
// exits, and Start tries another port, five in all. A server that prints
// nothing for wait is stopped.
func Start(ready string, command func(port int) *exec.Cmd, wait time.Duration) (url string, stop func(), err error) {
	var last error
	for range 5 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", nil, err
		}
		port := ln.Addr().(*net.TCPAddr).Port
		ln.Close()
		url = fmt.Sprintf("http://127.0.0.1:%d", port)
		cmd := command(port)
		Prepare(cmd)
		out, err := cmd.StdoutPipe()
		if err != nil {
			return "", nil, err
		}
		cmd.Stderr = cmd.Stdout
		if err := cmd.Start(); err != nil {
			return "", nil, err
		}
		said := make(chan error, 1)
		go func() { said <- says(out, ready+url) }()
		select {
		case err = <-said:
			if err == nil {
				return url, func() { Kill(cmd) }, nil
			}
			Kill(cmd)
		case <-time.After(wait):
			Kill(cmd)
			return "", nil, fmt.Errorf("it didn't start in %s: %v", wait, <-said)
		}
		last = err
	}
	return "", nil, fmt.Errorf("it stopped as it started, on five ports: %w", last)
}

// says reads what a server prints until a whole line ends in words, a quote
// after them aside, and goes on reading after that, so that the server never
// waits for a reader. If the server ends first, the error is the start of what
// it printed.
func says(out io.Reader, words string) error {
	var text strings.Builder
	r := bufio.NewReader(out)
	for {
		line, err := r.ReadString('\n')
		if err == nil && strings.HasSuffix(strings.TrimRight(line, "\"\r\n"), words) {
			go io.Copy(io.Discard, r)
			return nil
		}
		if text.Len() < 4<<10 {
			text.WriteString(line)
		}
		if err != nil {
			return errors.New(strings.TrimSpace(text.String()))
		}
	}
}
