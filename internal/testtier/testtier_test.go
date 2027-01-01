package testtier

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) { os.Exit(Main(m)) }

// A test binary started by another makes no folder for races: nobody would
// remove it if the process were killed.
func TestOneFolderForRaces(t *testing.T) {
	const child = "TESTTIER_TEST_CHILD"
	if os.Getenv(child) != "" {
		if made, _ := filepath.Glob(filepath.Join(os.TempDir(), "*")); len(made) > 0 {
			t.Errorf("the process started made %v", made)
		}
		return
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestOneFolderForRaces$", "-test.v")
	cmd.Env = append(os.Environ(), child+"=1", "TMPDIR="+dir, "TMP="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// What a test does in a process of its own is what it did.
func TestApart(t *testing.T) {
	const how = "TESTTIER_TEST_APART"
	switch os.Getenv(how) {
	case "": // the test itself
		t.Parallel()
	default:
		if Apart(t) {
			return
		}
		switch os.Getenv(how) {
		case "fails":
			t.Fatal("it is wrong")
		case "skips":
			t.Skip("not here")
		case "ends":
			os.Exit(0)
		}
		return
	}
	for does, want := range map[string]string{"passes": "--- PASS: TestApart ", "fails": "--- FAIL: TestApart ", "skips": "--- SKIP: TestApart ", "ends": "--- FAIL: TestApart "} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestApart$", "-test.v")
		cmd.Env = append(os.Environ(), how+"="+does)
		out, err := cmd.CombinedOutput()
		if fails := strings.Contains(want, "FAIL"); fails != (err != nil) || !strings.Contains("\n"+string(out), "\n"+want) || does == "fails" && !strings.Contains(string(out), "it is wrong") {
			t.Errorf("one that %s: %v\n%s", does, err, out)
		}
	}
}
