package play

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
)

const maxRunOutput int64 = 1_000_000_000
const outputLimitNotice = "Your bots have printed 1 GB in this run, the most botpoker saves. They play on, but the rest of what they print isn't saved."

var outputName = regexp.MustCompile(`^output-table[0-9]+(-seat[0-9]+)?\.txt$`)

// A session holds its run lock while playing. Its output files are appended
// on resume, so their sizes already include earlier attempts at a table.
func newOutputBudget(dir string, limit int64, notify func()) (*outputBudget, error) {
	b := &outputBudget{left: limit, notify: notify}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !outputName.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular output file", filepath.Join(dir, e.Name()))
		}
		b.left -= min(b.left, info.Size())
	}
	if b.left == 0 {
		b.warn.Do(b.notify)
	}
	return b, nil
}

// One budget covers all tables and all owned seats, but only their output
// sinks, after the helper's output accounting. Discarding bytes is success.
type outputBudget struct {
	mu     sync.Mutex
	left   int64
	warn   sync.Once
	notify func()
}

type budgetOutput struct {
	io.WriteCloser
	budget *outputBudget
}

func (w *budgetOutput) Write(p []byte) (int, error) {
	b := w.budget
	b.mu.Lock()
	take := int(min(int64(len(p)), b.left))
	n, err := 0, error(nil)
	if take != 0 {
		n, err = w.WriteCloser.Write(p[:take])
		b.left -= int64(n)
	}
	full := b.left == 0
	b.mu.Unlock()
	if full {
		b.warn.Do(b.notify)
	}
	if err != nil {
		return n, err
	}
	if n != take {
		return n, io.ErrShortWrite
	}
	return len(p), nil
}
