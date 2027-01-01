//go:build !linux

package compilechild

import "syscall"

// limitMemory does nothing: only Linux enforces a limit on a process's
// data. Elsewhere the compile's threads, and the limit on one function's
// code, bound what it holds at once.
func limitMemory(n uint64) error { return nil }

// noCoreDump does nothing: a core dump past the memory limit is Linux's
// concern, the only system that enforces the limit.
func noCoreDump() error { return nil }

// dieWithParent asks nothing: only Linux kills a child with its parent.
// The child's own timer (stopEnv) stops it.
func dieWithParent() *syscall.SysProcAttr { return nil }
