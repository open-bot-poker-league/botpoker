package bothelper

import (
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tie has Windows end the helper p when this program ends, however that
// ends. Without it p ends as its input closes, which a helper that is
// suspended doesn't notice. An error is not told: it leaves that way to end.
func tie(p *os.Process) {
	job, err := helpersJob()
	if err != nil {
		return
	}
	p.WithHandle(func(h uintptr) { windows.AssignProcessToJobObject(job, windows.Handle(h)) })
}

// helpersJob is the job of all this program's helpers. Its one handle is
// never closed and no other process has it, so Windows closes it as this
// program ends, and with it ends every process in the job.
var helpersJob = sync.OnceValues(func() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
})
