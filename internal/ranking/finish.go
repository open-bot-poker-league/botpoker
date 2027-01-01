package ranking

import "sort"

// FinishScale is the number of stored units in one Finish Point. It is
// divisible by every possible tie size, so the split sums exactly.
const FinishScale = 60

// FinishUnits awards 10/6/4/3/2/1 by chair net. A tie shares the points
// for all the places it occupies. Inputs and outputs are in chair order.
// The caller supplies one accepted, full six-seat table, including any
// stand-in play already attributed to an issued chair.
func FinishUnits(chips [6]int64) (units [6]int64) {
	places := [...]int64{10, 6, 4, 3, 2, 1}
	chairs := [...]int{0, 1, 2, 3, 4, 5}
	sort.Slice(chairs[:], func(i, j int) bool { return chips[chairs[i]] > chips[chairs[j]] })
	for start := 0; start < len(chairs); {
		end, points := start+1, places[start]
		for end < len(chairs) && chips[chairs[end]] == chips[chairs[start]] {
			points += places[end]
			end++
		}
		for _, chair := range chairs[start:end] {
			units[chair] = points * FinishScale / int64(end-start)
		}
		start = end
	}
	return units
}
