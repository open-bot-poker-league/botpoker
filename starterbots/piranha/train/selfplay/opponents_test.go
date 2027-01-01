package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A Starter Bot's name comes from the server, or from a folder: it is logged
// without a terminal's codes.
func TestOpponentsAreLoggedSafely(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such file names")
	}
	const name = "Eve\x1b[2J"
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name, name+".wasm"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	fish, err := findOpponents(t.Context(), []string{name}, dir, "", &log, nil)
	if err != nil || len(fish) != 1 || !strings.HasPrefix(log.String(), `selfplay: opponent Eve\x1b[2J built  `) {
		t.Errorf("%v, %v: %q", fish, err, log.String())
	}
}
