package play

import "testing"

func TestSeatChairsBalance(t *testing.T) {
	const seeds, tables = 2048, 6
	var byPosition [tables][Seats][Seats]int
	var left [tables][Seats]int
	var changedLeft int
	for seed := uint64(1); seed <= seeds; seed++ {
		prev := -1
		for table := range tables {
			order := seatChairs(seed, table+1, Seats)
			var seen [Seats]bool
			neighbor := -1
			for listed, chair := range order {
				if chair < 0 || chair >= Seats || seen[chair] {
					t.Fatalf("not a permutation: %v", order)
				}
				seen[chair] = true
				byPosition[table][listed][chair]++
				if chair == (order[0]+1)%Seats {
					neighbor = listed
				}
			}
			if neighbor < 1 {
				t.Fatalf("no left neighbor: %v", order)
			}
			left[table][neighbor]++
			if prev >= 0 && neighbor != prev {
				changedLeft++
			}
			prev = neighbor
		}
	}
	// Per-table checks catch any table or position accidentally held fixed.
	// A rotation can pass all marginals; the neighbor must also change within runs.
	for table := range tables {
		for _, row := range byPosition[table] {
			for _, n := range row {
				if n < 285 || n > 400 {
					t.Fatalf("imbalanced chairs at table %d: %v", table+1, row)
				}
			}
		}
		for _, n := range left[table][1:] {
			if n < 345 || n > 475 {
				t.Fatalf("imbalanced left neighbor at table %d: %v", table+1, left[table])
			}
		}
	}
	if changedLeft < seeds*(tables-1)*7/10 {
		t.Fatalf("left neighbor changed only %d times", changedLeft)
	}
}
