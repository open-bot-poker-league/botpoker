package compilechild

import "syscall"

// limitMemory caps this process's data (RLIMIT_DATA: its heap and its
// private mappings, which is where a compile's memory goes) at n bytes.
func limitMemory(n uint64) error {
	return syscall.Setrlimit(syscall.RLIMIT_DATA, &syscall.Rlimit{Cur: n, Max: n})
}

// noCoreDump keeps this process from dumping core. A compile stopped at
// the memory limit aborts (SIGABRT), and where cores go to a program (a
// core_pattern pipe: systemd-coredump, WSL's crash capture) the kernel
// ignores RLIMIT_CORE, so each bot refused so could send up to the limit
// there. A process that is not dumpable dumps no core at all.
func noCoreDump() error {
	const prSetDumpable = 4 // PR_SET_DUMPABLE, linux/prctl.h
	if _, _, e := syscall.RawSyscall(syscall.SYS_PRCTL, prSetDumpable, 0, 0); e != 0 {
		return e
	}
	return nil
}

// dieWithParent has the child killed if the parent dies first
// (PR_SET_DEATHSIG, which Go's exec sets in the child, and checks against
// a parent that died before it was set). Linux sends it when the thread
// that started the child ends; Go's threads end only with a goroutine
// locked to its thread, which no one here locks, and the child's own
// timer (stopEnv) covers the rest.
func dieWithParent() *syscall.SysProcAttr { return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL} }
