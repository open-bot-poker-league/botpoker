package limits

import "testing"

func TestMemoryBudget(t *testing.T) {
	const mib = 1 << 20
	for _, c := range []struct {
		peak int64
		want uint64
	}{
		{0, MemoryBytes}, // not measured
		{-1, MemoryBytes},
		{64 << 10, 32 * mib},
		{26 * mib, 32 * mib},
		{27 * mib, 33973863}, // 32.4 MiB, rounded up
		{100 * mib, 120 * mib},
		{853 * mib, 1073322394},
		{854 * mib, MemoryBytes},
		{MemoryBytes - 1, MemoryBytes},
		{MemoryBytes, MemoryBytes},
		{1<<63 - 1, MemoryBytes},
	} {
		if got := MemoryBudget(c.peak); got != c.want {
			t.Errorf("a peak of %d: a budget of %d, want %d", c.peak, got, c.want)
		}
	}
}

func TestMemoryLimit(t *testing.T) {
	const mib = 1 << 20
	for _, c := range []struct {
		peak, data int64
		want       uint64
	}{
		{0, 0, MemoryBytes},
		{0, 1, MemoryBytes - 1},
		{100 * mib, 0, 120 * mib},
		{100 * mib, 904 * mib, 120 * mib}, // the two are the same
		{100 * mib, 905 * mib, 119 * mib},
		{mib, MemoryBytes, 0},
		{mib, MemoryBytes + 1, 0},
	} {
		if got := MemoryLimit(c.peak, c.data); got != c.want {
			t.Errorf("a peak of %d beside %d of data: a limit of %d, want %d", c.peak, c.data, got, c.want)
		}
	}
}

func TestCheckMemoryPeak(t *testing.T) {
	const page = 64 << 10
	for _, c := range []struct {
		peak, data int64
		ok         bool
	}{
		{page, 0, true},
		{MemoryBytes, 0, true},
		{MemoryBytes - 300<<20, 300 << 20, true},
		{MemoryBytes - 300<<20 + page, 300 << 20, false},
		{MemoryBytes + page, 0, false},
		{page + 1, 0, false},
		{0, 0, false},
		{-page, 0, false},
		{page, MemoryBytes, false},
	} {
		if err := CheckMemoryPeak(c.peak, c.data); (err == nil) != c.ok {
			t.Errorf("a peak of %d beside %d of data: %v", c.peak, c.data, err)
		}
	}
}
