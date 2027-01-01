package room

import (
	"testing"
	"unsafe"
)

func TestTheSmallerOfFreeAndPromised(t *testing.T) {
	if n := unsafe.Sizeof(memoryStatusEx{}); n != 64 {
		t.Errorf("MEMORYSTATUSEX has %d bytes, want 64", n)
	}
	for _, c := range []struct{ phys, promise, want uint64 }{{5, 9, 5}, {9, 5, 5}, {9, 0, 0}} {
		m, err := memoryStatusEx{totalPhys: 16, availPhys: c.phys, availPageFile: c.promise}.memory()
		if err != nil || m != (Memory{Free: c.want, Total: 16}) {
			t.Errorf("%+v: %+v, %v", c, m, err)
		}
	}
}
