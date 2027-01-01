package bothelper

import (
	"fmt"
	"os"
)

// held is the memory that process pid has written to and keeps, in bytes: 0
// if the system doesn't say.
func held(pid int) uint64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	if err != nil {
		return 0
	}
	var size, resident, files uint64 // in pages; files are the program's own, and others mapped
	if _, err := fmt.Sscan(string(b), &size, &resident, &files); err != nil {
		return 0
	}
	return (resident - min(files, resident)) * uint64(os.Getpagesize())
}
