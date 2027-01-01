package cachework

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestRecoveryContinuesAndRetriesAfterFailure(t *testing.T) {
	bots := t.TempDir()
	blocked, removable, unknown := filepath.Join(bots, prefix+"1"), filepath.Join(bots, prefix+"2"), filepath.Join(bots, prefix+"notes")
	for _, dir := range []string{blocked, removable, unknown} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	attempted := false
	recoverWork(bots, func(dir string) error {
		if dir == blocked {
			attempted = true
			return fs.ErrPermission
		}
		return os.RemoveAll(dir)
	})
	if !attempted {
		t.Fatal("cleanup not attempted")
	}
	if _, err := os.Stat(removable); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cleanup stopped at first error: %v", err)
	}
	if _, err := os.Stat(blocked); err != nil {
		t.Fatalf("failed removal did not leave work for retry: %v", err)
	}
	Recover(bots)
	if _, err := os.Stat(blocked); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cleanup did not retry: %v", err)
	}
	if _, err := os.Stat(unknown); err != nil {
		t.Fatalf("uncertain folder touched: %v", err)
	}
}
