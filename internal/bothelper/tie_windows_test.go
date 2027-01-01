package bothelper

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// tieRole makes the test binary the program that starts a process and ties
// it to itself, or that process.
const tieRole = "BOTHELPER_TEST_TIE"

func TestMain(m *testing.M) {
	switch os.Getenv(tieRole) {
	case "program":
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), tieRole+"=helper")
		cmd.SysProcAttr = apart()
		if err := cmd.Start(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		tie(cmd.Process)
		fmt.Println(cmd.Process.Pid)
		time.Sleep(time.Minute)
	case "helper":
		time.Sleep(time.Minute)
	default:
		os.Exit(m.Run())
	}
}

// A helper that is suspended as its program is killed ends all the same.
func TestASuspendedHelperEndsWithItsProgram(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), tieRole+"=program")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	var pid uint32
	if _, err := fmt.Fscan(out, &pid); err != nil {
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_SUSPEND_RESUME|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	defer windows.TerminateProcess(h, 1)
	suspend := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtSuspendProcess")
	if status, _, _ := suspend.Call(uintptr(h)); status != 0 {
		t.Fatalf("not suspended: %#x", status)
	}
	if s, err := windows.WaitForSingleObject(h, 200); s != uint32(windows.WAIT_TIMEOUT) {
		t.Fatalf("it ended before its program did: %#x, %v", s, err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	if s, err := windows.WaitForSingleObject(h, 5000); s != windows.WAIT_OBJECT_0 {
		t.Errorf("it still runs 5 s after its program was killed: %#x, %v", s, err)
	}
}
