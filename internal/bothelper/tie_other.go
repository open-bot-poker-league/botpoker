//go:build !windows

package bothelper

import "os"

// tie does nothing: here the system sees to a helper left behind by its
// program (see apart).
func tie(*os.Process) {}
