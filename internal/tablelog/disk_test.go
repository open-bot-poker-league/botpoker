package tablelog

import (
	"errors"
	"slices"
)

var (
	errDisk  = errors.New("the disk failed")
	errCrash = errors.New("botpoker stopped here")
)

// disk keeps a log's lines, and forgets and fails.
type disk struct {
	lines   []Line
	flushed int // how many a power cut leaves for sure

	ops     int  // lines so far
	crashAt int  // the op, from 1, that botpoker never returns from (a panic with errCrash)
	done    bool // it is carried out all the same
	failAt  int  // the op that fails
}

func (d *disk) save(l Line, hand bool) error {
	d.ops++
	if d.ops == d.failAt {
		return errDisk
	}
	if d.ops != d.crashAt || d.done {
		d.lines = append(d.lines, l)
		if !hand {
			d.flushed = len(d.lines)
		}
	}
	if d.ops == d.crashAt {
		panic(errCrash)
	}
	return nil
}

// again is the disk as the next botpoker finds it. After a power cut only
// what was flushed is sure to be there, and here the first keep lines of
// what came after it.
func (d *disk) again(powerCut bool, keep int) *disk {
	n := len(d.lines)
	if powerCut {
		n = min(n, d.flushed+keep)
	}
	return &disk{lines: slices.Clone(d.lines[:n]), flushed: n}
}

func open(d *disk, t Table) (*Log, error) { return Open(t, d.lines, d.save) }
