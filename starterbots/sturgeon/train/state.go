package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/starterbots/sturgeon/cfr6"
)

// The state file (little-endian) is everything a run needs to continue:
//
//	8 bytes     "CFR6STAT"
//	uint32      format version, stateVersion
//	uint32      n, then n bytes of JSON: stateHeader
//	then        Infosets records in ascending key order, each the key
//	            (uint64), the traverser's visits (uint32), then NumActions
//	            regrets and NumActions strategy sums (float32)
//	then        the sha256 of everything before it
//
// The records don't depend on where the table kept them, so a run saved
// and continued writes the same file as one that never stopped.
const (
	stateMagic   = "CFR6STAT"
	stateVersion = 1
	recordSize   = 8 + 4 + 2*4*cfr6.NumActions
)

type stateHeader struct {
	Abstraction string `json:"abstraction"`
	Actions     int    `json:"actions"`
	Config      Config `json:"config"`
	Iterations  int64  `json:"iterations"`
	Discounts   int64  `json:"discounts"`
	Capacity    int    `json:"capacity"`
	Infosets    int64  `json:"infosets"`
}

// discounts is how many linear-CFR discounts a run has applied after its
// first iterations: one at each multiple of DiscountEvery up to
// LinearUntil.
func (c Config) discounts(iterations int64) int64 {
	if c.DiscountEvery <= 0 {
		return 0
	}
	return min(iterations, c.LinearUntil) / c.DiscountEvery
}

// Save writes the trainer's state to path, replacing it only once the
// new file is complete.
func (tr *Trainer) Save(path string) error {
	T := tr.T
	slots := make([]int, 0, T.Used())
	for i, k := range T.keys {
		if k != 0 {
			slots = append(slots, i)
		}
	}
	slices.SortFunc(slots, func(a, b int) int {
		switch ka, kb := T.keys[a], T.keys[b]; {
		case ka < kb:
			return -1
		case ka > kb:
			return 1
		}
		return 0
	})
	head, err := json.Marshal(stateHeader{Abstraction: cfr6.AbstractionID, Actions: cfr6.NumActions, Config: tr.Cfg,
		Iterations: tr.Iterations(), Discounts: tr.disc, Capacity: len(T.keys), Infosets: int64(len(slots))})
	if err != nil {
		return err
	}
	return writeFile(path, func(f io.Writer) error {
		sum := sha256.New()
		w := bufio.NewWriterSize(io.MultiWriter(f, sum), 1<<20)
		w.WriteString(stateMagic)
		binary.Write(w, binary.LittleEndian, [2]uint32{stateVersion, uint32(len(head))})
		w.Write(head)
		var rec [recordSize]byte
		for _, i := range slots {
			binary.LittleEndian.PutUint64(rec[0:], T.keys[i])
			binary.LittleEndian.PutUint32(rec[8:], T.visits[i].Load())
			for a := 0; a < cfr6.NumActions; a++ {
				binary.LittleEndian.PutUint32(rec[12+4*a:], T.regret[i*cfr6.NumActions+a].Load())
				binary.LittleEndian.PutUint32(rec[12+4*(cfr6.NumActions+a):], T.sum[i*cfr6.NumActions+a].Load())
			}
			if _, err := w.Write(rec[:]); err != nil {
				return err
			}
		}
		if err := w.Flush(); err != nil {
			return err
		}
		_, err := f.Write(sum.Sum(nil))
		return err
	})
}

// Load reads a state Save wrote into a new trainer with workers workers.
// capacity is its table's slots, a power of two; 0 keeps the saved run's, up
// to maxSavedCapacity.
// Everything is checked before the trainer is returned: the abstraction,
// the settings, every record and the file's sha256.
func Load(path string, capacity, workers int) (*Trainer, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tr, err := load(f, capacity, workers)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return tr, nil
}

func load(f io.Reader, capacity, workers int) (*Trainer, error) {
	sum := sha256.New()
	br := bufio.NewReaderSize(f, 1<<20)
	r := hashReader{br, sum} // what is read through r counts toward the sha256
	var pre [16]byte
	if _, err := io.ReadFull(r, pre[:]); err != nil {
		return nil, errors.New("not a training state: too short")
	}
	if string(pre[:8]) != stateMagic {
		return nil, errors.New("not a training state")
	}
	if v := binary.LittleEndian.Uint32(pre[8:]); v != stateVersion {
		return nil, fmt.Errorf("a training state of format %d; this trainer reads %d", v, stateVersion)
	}
	n := binary.LittleEndian.Uint32(pre[12:])
	if n > 1<<16 {
		return nil, fmt.Errorf("a header of %d bytes", n)
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(r, raw); err != nil {
		return nil, errors.New("the file ends in its header")
	}
	var h stateHeader
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return nil, fmt.Errorf("its header: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("more after its header")
	}
	if h.Abstraction != cfr6.AbstractionID || h.Actions != cfr6.NumActions {
		return nil, fmt.Errorf("trained on abstraction %s with %d actions; this code is %s with %d", botlabel.Show(h.Abstraction), h.Actions, cfr6.AbstractionID, cfr6.NumActions)
	}
	if err := h.Config.check(); err != nil {
		return nil, fmt.Errorf("its settings: %w", err)
	}
	if h.Iterations < 0 || h.Discounts != h.Config.discounts(h.Iterations) {
		return nil, fmt.Errorf("%d discounts after %d iterations; its settings make %d", h.Discounts, h.Iterations, h.Config.discounts(h.Iterations))
	}
	if !powerOfTwo(h.Capacity) {
		return nil, fmt.Errorf("a capacity of %d", h.Capacity)
	}
	if capacity == 0 {
		if h.Capacity > maxSavedCapacity {
			return nil, fmt.Errorf("it asks for a table of %d slots, which takes %.0f GiB; if you want that, give --capacity %[1]d", h.Capacity, float64(h.Capacity)*slotBytes/(1<<30))
		}
		capacity = h.Capacity
	}
	if h.Infosets < 0 || h.Infosets > maxInfosets(capacity) {
		return nil, fmt.Errorf("%d infosets: a table of %d slots holds %d; give a larger capacity", h.Infosets, capacity, maxInfosets(capacity))
	}
	tr := New(h.Config, capacity, workers)
	tr.iters.Store(h.Iterations)
	tr.disc = h.Discounts
	T := tr.T
	var rec [recordSize]byte
	var last uint64
	for k := int64(0); k < h.Infosets; k++ {
		if _, err := io.ReadFull(r, rec[:]); err != nil {
			return nil, fmt.Errorf("the file ends at infoset %d of %d", k, h.Infosets)
		}
		key := binary.LittleEndian.Uint64(rec[0:])
		if key == 0 || (k > 0 && key <= last) {
			return nil, fmt.Errorf("infoset %d: its keys are not ascending", k)
		}
		last = key
		i := T.Slot(key)
		if i < 0 {
			return nil, fmt.Errorf("infoset %d found no slot; give a larger capacity", k)
		}
		T.visits[i].Store(binary.LittleEndian.Uint32(rec[8:]))
		for a := 0; a < cfr6.NumActions; a++ {
			rg := binary.LittleEndian.Uint32(rec[12+4*a:])
			sm := binary.LittleEndian.Uint32(rec[12+4*(cfr6.NumActions+a):])
			if !finite(rg) || !finite(sm) || math.Float32frombits(sm) < 0 {
				return nil, fmt.Errorf("infoset %d: a regret or sum that is not a number, or a negative sum", k)
			}
			T.regret[i*cfr6.NumActions+a].Store(rg)
			T.sum[i*cfr6.NumActions+a].Store(sm)
		}
	}
	want := sum.Sum(nil)
	var got [sha256.Size]byte
	if _, err := io.ReadFull(br, got[:]); err != nil {
		return nil, errors.New("the file ends before its sha256")
	}
	if !bytes.Equal(got[:], want) {
		return nil, errors.New("its sha256 does not match: the file is damaged")
	}
	if _, err := br.ReadByte(); err != io.EOF {
		return nil, errors.New("more after its sha256")
	}
	return tr, nil
}

type hashReader struct {
	r io.Reader
	h io.Writer
}

func (r hashReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.h.Write(p[:n])
	return n, err
}

func finite(bits uint32) bool {
	x := float64(math.Float32frombits(bits))
	return !math.IsNaN(x) && !math.IsInf(x, 0)
}

func powerOfTwo(n int) bool { return n >= 1 && n&(n-1) == 0 }

// maxInfosets is how many infosets a table of capacity slots stores
// before it turns new ones away (Table.Slot).
func maxInfosets(capacity int) int64 { return int64(capacity-1)*7/10 + 1 }

// writeFile writes path through write, replacing it only once the new
// file is complete and on disk. The new file is made in a folder of its own
// beside path, so a link in a run folder from somebody else is replaced and
// never written through.
func writeFile(path string, write func(io.Writer) error) error {
	dir, err := os.MkdirTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmp, err := os.Create(filepath.Join(dir, filepath.Base(path)))
	if err != nil {
		return err
	}
	if err := write(tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
