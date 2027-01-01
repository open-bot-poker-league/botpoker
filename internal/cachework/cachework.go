// Package cachework names transient folders belonging to home-lock-aware
// cache writers. Older writers use .fetch-* and do not all take the lock.
package cachework

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const prefix = ".run-fetch-"

// New makes a work folder beside the final cache entry. The caller must hold
// the botpoker home run lock across creation, writes and promotion or removal.
func New(bots string) (string, error) { return os.MkdirTemp(bots, prefix) }

// Recover attempts to remove abandoned work. The caller must hold the home
// run lock, so there can be no live writer in this namespace. Leave legacy
// .fetch-* folders alone regardless of age: their writers may still be alive.
func Recover(bots string) { recoverWork(bots, os.RemoveAll) }

func recoverWork(bots string, remove func(string) error) {
	entries, _ := os.ReadDir(bots)
	for _, e := range entries {
		suffix, ok := strings.CutPrefix(e.Name(), prefix)
		if !ok || !e.IsDir() {
			continue
		}
		n, err := strconv.ParseUint(suffix, 10, 32)
		if err == nil && strconv.FormatUint(n, 10) == suffix {
			_ = remove(filepath.Join(bots, e.Name())) // retry on the next acquisition
		}
	}
}
