//go:build unix

package main

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A run's files get the rights the coach's umask gives new files.
func TestWriteFileKeepsTheUmask(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0))
	for mask, want := range map[int]os.FileMode{0o077: 0o600, 0o022: 0o644} {
		syscall.Umask(mask)
		path := filepath.Join(t.TempDir(), "x")
		if err := writeFile(path, func(w io.Writer) error { _, err := w.Write([]byte("x")); return err }); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode() != want {
			t.Errorf("umask %03o: %v %v, want %v", mask, fi, err, want)
		}
	}
}
