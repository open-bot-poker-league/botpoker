//go:build cgo

package room

/*
#include <mach/mach.h>
#include <mach/mach_host.h>
#include <sys/sysctl.h>

static int vm(vm_statistics64_data_t *s) {
	mach_msg_type_number_t n = HOST_VM_INFO64_COUNT;
	mach_port_t host = mach_host_self();
	int r = host_statistics64(host, HOST_VM_INFO64, (host_info64_t)s, &n);
	mach_port_deallocate(mach_task_self(), host);
	return r;
}

static int number(const char *name, void *to, size_t size) {
	size_t n = size;
	return sysctlbyname(name, to, &n, NULL, 0) == 0 && n == size;
}
static int total(uint64_t *to) { return number("hw.memsize", to, sizeof *to); }
static int level(int *to) { return number("kern.memorystatus_vm_pressure_level", to, sizeof *to); }
static uint64_t page(void) { return vm_kernel_page_size; }
*/
import "C"

import "fmt"

// read counts the pages that are free, that nothing has used lately, and
// that their owner said may go: macOS keeps few pages free on purpose. The
// system's own word that it is short of memory comes with it.
func read() (Memory, error) {
	var s C.vm_statistics64_data_t
	if r := C.vm(&s); r != 0 {
		return Memory{}, fmt.Errorf("host_statistics64: error %d", int(r))
	}
	var total C.uint64_t
	if C.total(&total) == 0 || total == 0 {
		return Memory{}, fmt.Errorf("sysctl hw.memsize gives nothing")
	}
	level := C.int(1)
	C.level(&level) // 1 is normal, 2 a warning, 4 critical; without it, the pages decide
	// free_count has the speculative pages in it already.
	pages := uint64(s.free_count) + uint64(s.inactive_count) + uint64(s.purgeable_count)
	return Memory{Free: min(pages*uint64(C.page()), uint64(total)), Total: uint64(total), Pressed: level > 1}, nil
}
