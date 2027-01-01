package scores

import (
	"encoding/json"
	"math"
	"testing"
)

// Under MinTables a result's ± is from its hands, else from its tables, each
// weighing as its hands do: a table cut off after one wild hand hardly counts.
func TestResult(t *testing.T) {
	const n, sum, squares = 6000, 12_000., 6e8
	_, byHands := Rate(n, sum, squares, 100)
	if want := 2 * math.Sqrt((squares-sum*sum/n)/(n-1)/n); math.Abs(byHands-want) > 1e-9 {
		t.Fatalf("by hands ± %v, want %v", byHands, want)
	}
	var tables Tables
	tables.Add(0, 0)
	for i, chips := range []int64{4000, -1000, 3000, 6000, 0} {
		if bb100, se2 := Result(n, sum, squares, tables, 100); bb100 != 2 || se2 != byHands {
			t.Errorf("%d tables: %v ± %v, want 2 ± %v", i, bb100, se2, byHands)
		}
		tables.Add(1200, chips)
	}
	// 2 less each table's bb/100: -4/3, 17/6, -1/2, -3, 2.
	want := 2 * math.Sqrt((16./9+289./36+1./4+9+4)/4/5)
	if _, se2 := Result(n, sum, squares, tables, 100); math.Abs(se2-want) > 1e-9 {
		t.Errorf("five tables: ± %v, want %v", se2, want)
	}
	tables.Add(1, 5000)
	if se2, _ := tables.SE2(100); se2 > 1.5*want {
		t.Errorf("one hand of a sixth table took ± from %v to %v", want, se2)
	}
}

// Scores of an older botpoker have one standard error, as se.
func TestScoresWithSE(t *testing.T) {
	var s Scores
	if err := json.Unmarshal([]byte(`{"hands": 9007199254740993, "rank": {"se": 0.5}, "tables": [{"bb100": 3, "se": 1.25}], "opponents": [{"own": {"se": 4}, "you": {"se2": 7}}]}`), &s); err != nil {
		t.Fatal(err)
	}
	if s.Hands != 9007199254740993 || s.Rank.SE2 != 1 || s.Tables[0].SE2 != 2.5 || s.Opponents[0].Own.SE2 != 8 || s.Opponents[0].You.SE2 != 7 {
		t.Errorf("%+v", s)
	}
}
