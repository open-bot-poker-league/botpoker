package room

import (
	"fmt"
	"syscall"
	"unsafe"
)

var globalMemoryStatusEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// memoryStatusEx is Windows' MEMORYSTATUSEX.
type memoryStatusEx struct {
	length, load                 uint32
	totalPhys, availPhys         uint64
	totalPageFile, availPageFile uint64 // of what Windows may promise (commit), not the file alone
	totalVirtual, availVirtual   uint64
	availExtendedVirtual         uint64
}

// read is the smaller of the memory that is free and what Windows would
// still promise a program: it refuses memory once it has promised as much as
// it has, used or not.
func read() (Memory, error) {
	if err := globalMemoryStatusEx.Find(); err != nil {
		return Memory{}, err
	}
	s := memoryStatusEx{length: uint32(unsafe.Sizeof(memoryStatusEx{}))}
	if ok, _, err := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&s))); ok == 0 {
		return Memory{}, fmt.Errorf("GlobalMemoryStatusEx: %w", err)
	}
	return s.memory()
}

func (s memoryStatusEx) memory() (Memory, error) {
	if s.totalPhys == 0 {
		return Memory{}, fmt.Errorf("GlobalMemoryStatusEx: no memory at all")
	}
	return Memory{Free: min(s.availPhys, s.availPageFile), Total: s.totalPhys}, nil
}
