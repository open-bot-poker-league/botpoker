// Package fuel summarizes guest decision fuel without retaining decisions.
package fuel

import (
	"encoding/json"
	"errors"
	"math/bits"
)

// Summary is decision fuel for the challenger across all tables. Percentiles
// are nearest-rank upper estimates; mean and max use the measured values.
type Summary struct {
	Decisions uint64  `json:"decisions"`
	Mean      float64 `json:"mean"`
	P95       uint64  `json:"p95"`
	P99       uint64  `json:"p99"`
	Max       uint64  `json:"max"`
}

// Meter uses fixed-width counters, exact below 64 and grouped by the six
// leading bits above that. Each nonempty bin's upper bound is less than
// 3.125% above any sample in it. A meter belongs to one table goroutine.
type Meter struct {
	counts        [64 + 58*32]uint64
	n, total, max uint64
}

func (m *Meter) Add(used uint64) {
	shift := max(0, bits.Len64(used)-6)
	m.counts[32*shift+int(used>>shift)]++
	m.n++
	m.total += used
	m.max = max(m.max, used)
}

// Merge combines samples, not table percentiles, after play has finished.
func (m *Meter) Merge(o *Meter) {
	for i, n := range o.counts {
		m.counts[i] += n
	}
	m.n += o.n
	m.total += o.total
	m.max = max(m.max, o.max)
}

func (m *Meter) Summary() *Summary {
	if m.n == 0 {
		return nil
	}
	return &Summary{Decisions: m.n, Mean: float64(m.total) / float64(m.n), P95: m.percentile(95), P99: m.percentile(99), Max: m.max}
}

func (m *Meter) percentile(p uint64) uint64 {
	// ceil(p*n/100), without multiplying the count by p.
	rank := m.n - (m.n/100)*(100-p) - (m.n%100)*(100-p)/100
	var seen uint64
	for i, count := range m.counts {
		seen += count
		if seen < rank {
			continue
		}
		if i < 64 {
			return uint64(i)
		}
		shift := (i - 32) / 32
		upper := ((uint64(i-32*shift) + 1) << shift) - 1
		return min(upper, m.max)
	}
	panic("fuel: percentile rank outside histogram")
}

// meterJSON is a Meter as JSON: its bins that hold any, each with its count.
type meterJSON struct {
	Readings uint64      `json:"readings"` // the decisions measured
	Total    uint64      `json:"total"`
	Max      uint64      `json:"max"`
	Bins     [][2]uint64 `json:"bins"`
}

func (m *Meter) MarshalJSON() ([]byte, error) {
	j := meterJSON{Readings: m.n, Total: m.total, Max: m.max, Bins: [][2]uint64{}}
	for i, n := range m.counts {
		if n > 0 {
			j.Bins = append(j.Bins, [2]uint64{uint64(i), n})
		}
	}
	return json.Marshal(j)
}

func (m *Meter) UnmarshalJSON(b []byte) error {
	var j meterJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*m = Meter{n: j.Readings, total: j.Total, max: j.Max}
	var n uint64
	for _, x := range j.Bins {
		if x[0] >= uint64(len(m.counts)) || m.counts[x[0]] != 0 {
			return errors.New("fuel: bins that are not a meter's")
		}
		m.counts[x[0]] = x[1]
		n += x[1]
	}
	if n != j.Readings {
		return errors.New("fuel: bins that don't add up to the readings")
	}
	return nil
}
