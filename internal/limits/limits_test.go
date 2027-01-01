package limits

import (
	"archive/tar"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

// The guide to building a bot states these limits; it must say what the
// checks enforce.
func TestTheGuideStatesTheLimits(t *testing.T) {
	raw, err := os.ReadFile("../../docs/runtime.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []string{
		fmt.Sprintf("| the wasm module | %d MiB |", WasmBytes>>20),
		fmt.Sprintf("| its data files, all together | %d GiB |", DataBytes>>30),
		fmt.Sprintf("| how many data files | %d |", DataFiles),
		fmt.Sprintf("| a data file's path inside the folder | %d bytes |", PathBytes),
		fmt.Sprintf("| functions in the wasm module | %d |", Functions),
		fmt.Sprintf("| the code of any one function | %d KiB |", FunctionBytes>>10),
		fmt.Sprintf("| the module's code, all together | %d MiB |", CodeBytes>>20),
		fmt.Sprintf("| local variables its functions declare, all together | %d |", Locals),
		fmt.Sprintf("| time to compile the module | %d s |", CompileSeconds),
		fmt.Sprintf("| memory to compile it (Linux only) | %d GiB |", CompileMemory>>30),
		fmt.Sprintf("| the module once compiled | %d MiB |", CompiledBytes>>20),
	} {
		if !strings.Contains(string(raw), row) {
			t.Errorf("docs/runtime.md has no row %q", row)
		}
	}
	if WasmBytes%(1<<20) != 0 || DataBytes%(1<<30) != 0 || FunctionBytes%(1<<10) != 0 || CodeBytes%(1<<20) != 0 || CompileMemory%(1<<30) != 0 || CompiledBytes%(1<<20) != 0 {
		t.Fatal("a limit is no longer a whole number of MiB or GiB: reword the guide's table")
	}
}

// The biggest data.tar the CLI writes, as many files as allowed at the
// longest path, weighs well under its files' bytes plus TarSlack.
func TestTarSlackHoldsTheBiggestTarsHeaders(t *testing.T) {
	var n countWriter
	tw := tar.NewWriter(&n)
	for i := range DataFiles {
		name := fmt.Sprintf("%04d/%s", i, strings.Repeat("p", PathBytes-5))
		hd := &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: 1, Format: tar.FormatPAX}
		if err := tw.WriteHeader(hd); err != nil {
			t.Fatal(err)
		}
		io.WriteString(tw, "x")
	}
	tw.Close()
	if over := int64(n) - DataFiles; over > TarSlack/4 {
		t.Fatalf("headers and padding of %d bytes leave too little of TarSlack (%d)", over, TarSlack)
	}
}

type countWriter int64

func (c *countWriter) Write(p []byte) (int, error) {
	*c += countWriter(len(p))
	return len(p), nil
}
