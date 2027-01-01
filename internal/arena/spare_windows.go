package arena

import "syscall"

var (
	kernel32     = syscall.NewLazyDLL("kernel32.dll")
	virtualAlloc = kernel32.NewProc("VirtualAlloc")
	virtualFree  = kernel32.NewProc("VirtualFree")
)

func spare(n uintptr) bool {
	const commitReserve, readWrite, release = 0x3000, 0x04, 0x8000
	p, _, _ := virtualAlloc.Call(0, n, commitReserve, readWrite)
	if p == 0 {
		return false
	}
	virtualFree.Call(p, 0, release)
	return true
}
