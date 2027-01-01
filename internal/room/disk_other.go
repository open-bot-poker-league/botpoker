//go:build !linux && !darwin && !windows

package room

import (
	"errors"
	"runtime"
)

func readDisk(string) (Disk, error) {
	return Disk{}, errors.New("this botpoker can't ask " + runtime.GOOS + " for it")
}
