package fuel

import (
	"encoding/json"
	"testing"
)

func TestMergeAndNearestRank(t *testing.T) {
	var a, b Meter
	a.Merge(&b)
	if a.Summary() != nil {
		t.Fatal("summary without samples")
	}
	// Disparate table sizes: averaging per-table quantiles would be wrong.
	for range 94 {
		a.Add(0)
	}
	for range 5 {
		b.Add(1_000_000)
	}
	b.Add(1_000_000_000)
	a.Merge(&b)
	f := a.Summary()
	if f.Decisions != 100 || f.Mean != 10_050_000 || f.Max != 1_000_000_000 || f.P95 != f.P99 || f.P95 < 1_000_000 || f.P95 >= 1_031_250 {
		t.Fatalf("summary: %+v", f)
	}
}

func TestBinEdges(t *testing.T) {
	for k := range 64 {
		for _, n := range []uint64{(1 << k) - 1, 1 << k, (1 << k) + 1} {
			var m Meter
			m.Add(n)
			upper := n + n/32
			if upper < n {
				upper = ^uint64(0)
			}
			m.max = ^uint64(0) // let the bin boundary show, not the max clipping
			got := m.percentile(99)
			if got < n || got > upper || (n < 64 && got != n) {
				t.Fatalf("%d: upper estimate %d", n, got)
			}
		}
	}
}

// A meter that was JSON adds up as it did.
func TestAMeterAsJSON(t *testing.T) {
	var a, b, sum Meter
	for k := range uint64(64) {
		a.Add(1 << k >> 6)
		b.Add(3 * k)
	}
	sum.Merge(&a)
	sum.Merge(&b)
	raw, err := json.Marshal(&a)
	if err != nil {
		t.Fatal(err)
	}
	var again Meter
	if err := json.Unmarshal(raw, &again); err != nil || again != a {
		t.Fatalf("%v: %s", err, raw)
	}
	again.Merge(&b)
	if *again.Summary() != *sum.Summary() {
		t.Errorf("%+v, want %+v", again.Summary(), sum.Summary())
	}
	for _, bad := range []string{`{"readings":1,"bins":[[1920,1]]}`, `{"readings":2,"bins":[[1,1]]}`, `{"readings":2,"bins":[[1,1],[1,1]]}`} {
		if json.Unmarshal([]byte(bad), new(Meter)) == nil {
			t.Errorf("%s: read", bad)
		}
	}
}
