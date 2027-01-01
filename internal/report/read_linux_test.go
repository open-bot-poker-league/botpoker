package report

import (
	"strings"
	"testing"
)

// A file that holds more than its size says, as one that grows after it
// is checked does, is read no further than the limit, and refused.
// /proc/self/status says it is 0 bytes and holds hundreds.
func TestReadStopsAtTheLimitWhateverTheSizeSaid(t *testing.T) {
	_, err := readFile("/proc/self/status", 10)
	if err == nil || !strings.HasSuffix(err.Error(), " grew past the 10 bytes a run's results.json may be as it was read: not a run's results") {
		t.Fatalf("%v", err)
	}
}
