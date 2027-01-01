//go:build !linux && !windows && !(darwin && cgo)

package bothelper

func held(pid int) uint64 { return 0 }
