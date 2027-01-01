package bothelper

import (
	"syscall"
	"unsafe"
)

var getProcessMemoryInfo = syscall.NewLazyDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

// memoryCounters is Windows' PROCESS_MEMORY_COUNTERS.
type memoryCounters struct {
	size, faults                                     uint32
	peakWorkingSet, workingSet                       uintptr
	peakPagedPool, pagedPool, peakNonPaged, nonPaged uintptr
	promised, peakPromised                           uintptr
}

// held is the memory that process pid has written to and keeps, in bytes: 0
// if the system doesn't say. It is no more than what Windows has promised
// the process, as its working set counts files too.
func held(pid int) uint64 {
	const queryLimitedInformation = 0x1000
	h, err := syscall.OpenProcess(queryLimitedInformation, false, uint32(pid))
	if err != nil {
		return 0
	}
	defer syscall.CloseHandle(h)
	if getProcessMemoryInfo.Find() != nil {
		return 0
	}
	c := memoryCounters{size: uint32(unsafe.Sizeof(memoryCounters{}))}
	if ok, _, _ := getProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.size)); ok == 0 {
		return 0
	}
	return uint64(min(c.workingSet, c.promised))
}
