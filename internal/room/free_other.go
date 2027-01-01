//go:build !linux && !windows && !(darwin && cgo)

package room

import (
	"errors"
	"runtime"
)

func read() (Memory, error) {
	return Memory{}, errors.New("this botpoker can't ask " + runtime.GOOS + " for it")
}
