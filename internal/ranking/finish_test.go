package ranking

import "testing"

func TestFinishUnits(t *testing.T) {
	for _, c := range []struct {
		name        string
		chips, want [6]int64
	}{
		{"chair order differs from finish", [6]int64{0, 70, -50, 10, 20, -50}, [6]int64{180, 600, 90, 240, 360, 90}},
		{"ties across the top three and next two", [6]int64{2, -1, 2, -1, 2, -4}, [6]int64{400, 150, 400, 150, 400, 60}},
		{"all tied", [6]int64{}, [6]int64{260, 260, 260, 260, 260, 260}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := FinishUnits(c.chips); got != c.want {
				t.Fatalf("units %v, want %v", got, c.want)
			}
		})
	}
}
