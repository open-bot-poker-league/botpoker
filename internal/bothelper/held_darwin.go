//go:build cgo

package bothelper

/*
#include <libproc.h>
#include <sys/resource.h>

static uint64_t held(int pid) {
	struct rusage_info_v0 r;
	if (proc_pid_rusage(pid, RUSAGE_INFO_V0, (rusage_info_t *)&r) != 0) return 0;
	return r.ri_phys_footprint < r.ri_resident_size ? r.ri_phys_footprint : r.ri_resident_size;
}
*/
import "C"

// held is the memory that process pid has written to and keeps, in bytes: 0
// if the system doesn't say.
func held(pid int) uint64 { return uint64(C.held(C.int(pid))) }
