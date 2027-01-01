package room

import "golang.org/x/sys/windows"

func readDisk(dir string) (Disk, error) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return Disk{}, err
	}
	volume := make([]uint16, len(dir)+windows.MAX_PATH)
	if err := windows.GetVolumePathName(name, &volume[0], uint32(len(volume))); err != nil {
		return Disk{}, err
	}
	var free, total, all uint64
	if err := windows.GetDiskFreeSpaceEx(name, &free, &total, &all); err != nil {
		return Disk{}, err
	}
	return Disk{ID: windows.UTF16ToString(volume), Free: free}, nil
}
