package ranking

import "testing"

// A row has no ± to show if it has too few tables, or tables all alike.
func TestARowsPlusMinus(t *testing.T) {
	for want, se2 := range map[string]*float64{"": nil, "<0.1": new(0.04), "12.3": new(12.34)} {
		if got := (Row{SE2: se2}).PlusMinus(); got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
	if got := (Row{SE2: new(float64)}).PlusMinus(); got != "" {
		t.Errorf("%q over tables all alike", got)
	}
}
