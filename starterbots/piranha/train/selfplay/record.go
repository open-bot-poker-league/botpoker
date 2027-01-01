package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"

	"github.com/open-bot-poker-league/botpoker/starterbots/piranha/nn"
)

// A batch file is the decisions of the learner's chairs in one round, for
// train.py: a 16-byte header, then fixed-size records, all little endian.
// train/nets.py reads it with numpy (BATCH_RECORD); the two sides are
// pinned to testdata/record.bin.
//
// Header: the magic "PTB1", the record size (uint32), the record count
// (uint64).
//
// Record (RecordSize bytes, packed):
//
//	ones    [128]uint16  the encoding's binary features (nn.Obs), 0xFFFF after the last
//	reals   [144]float32 the encoding's reals
//	others  [10]uint16   the hole cards of the seats 1 to 5 to the player's left, two each, 0xFFFF for a seat that has folded or is empty (the critic's input only)
//	entry   uint8        the menu entry drawn
//	street  uint8        0 preflop to 3 river
//	mask    uint16       the legal menu entries, bit i for entry i
//	logp    float32      the entry's log probability when it was drawn
//	reward  float32      the chair's result for the hand, in big blinds
//	equity  float32      the chair's share of the pot at a showdown against the live hands, over the cards to come (the critic's input only)
const (
	BatchMagic = "PTB1"
	headerSize = 16
	nOthers    = 10
	none       = 0xFFFF
	RecordSize = 2*nn.MaxOnes + 4*nn.R + 2*nOthers + 1 + 1 + 2 + 4 + 4 + 4
)

// Record is one decision.
type Record struct {
	Obs    nn.Obs
	Others [nOthers]uint16
	Entry  uint8
	Street uint8
	Mask   nn.Mask
	LogP   float32
	Reward float32
	Equity float32
}

// put writes r into b, which holds RecordSize bytes.
func (r *Record) put(b []byte) {
	le := binary.LittleEndian
	o := 0
	for i := range nn.MaxOnes {
		v := uint16(none)
		if i < r.Obs.N {
			v = r.Obs.Ones[i]
		}
		le.PutUint16(b[o:], v)
		o += 2
	}
	for _, v := range r.Obs.Reals {
		le.PutUint32(b[o:], math.Float32bits(v))
		o += 4
	}
	for _, v := range r.Others {
		le.PutUint16(b[o:], v)
		o += 2
	}
	b[o], b[o+1] = r.Entry, r.Street
	o += 2
	le.PutUint16(b[o:], uint16(r.Mask))
	o += 2
	for _, v := range []float32{r.LogP, r.Reward, r.Equity} {
		le.PutUint32(b[o:], math.Float32bits(v))
		o += 4
	}
	if o != RecordSize {
		panic(fmt.Sprintf("selfplay: a record of %d bytes, want %d", o, RecordSize))
	}
}

// writeBatch writes the batch file of records rs to w.
func writeBatch(w io.Writer, rs []Record) error {
	h := make([]byte, headerSize)
	copy(h, BatchMagic)
	binary.LittleEndian.PutUint32(h[4:], RecordSize)
	binary.LittleEndian.PutUint64(h[8:], uint64(len(rs)))
	if _, err := w.Write(h); err != nil {
		return err
	}
	b := make([]byte, RecordSize)
	for i := range rs {
		rs[i].put(b)
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	return nil
}

func putFloat(b []byte, v float32) { binary.LittleEndian.PutUint32(b, math.Float32bits(v)) }
