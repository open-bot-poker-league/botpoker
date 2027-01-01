package arena

import (
	"errors"
	"fmt"
	"os"
	goruntime "runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// The system's refusal of memory is told in plain words, and nothing else is
// taken for it.
func TestACompiledModuleThatWouldNotLoad(t *testing.T) {
	t.Parallel()
	refusal := "Cannot allocate memory (os error 12)"
	if goruntime.GOOS == "windows" {
		refusal = "The paging file is too small for this operation to complete. (os error 1455)"
	}
	if err := notLoaded(errors.New("mmap failed to allocate 0xb2b000 bytes\n\nCaused by:\n    " + refusal)); err != ErrNoMemory {
		t.Errorf("refused memory: %v", err)
	}
	for _, text := range []string{"Permission denied (os error 13)", "(os error 120)", "compiled module is 12 bytes", ""} {
		if err := notLoaded(errors.New(text)); errors.Is(err, ErrNoMemory) || !strings.HasSuffix(err.Error(), text) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

// DeserializeAs says it so, and not as the runtime does.
func TestDeserializeWithoutMemory(t *testing.T) {
	// Not parallel: it changes deserialize.
	defer func(was func(*wasmtime.Engine, []byte) (*wasmtime.Module, error)) { deserialize = was }(deserialize)
	n := 12
	if goruntime.GOOS == "windows" {
		n = 1455
	}
	deserialize = func(*wasmtime.Engine, []byte) (*wasmtime.Module, error) {
		return nil, fmt.Errorf("mmap failed to allocate 0xb2b000 bytes (os error %d)", n)
	}
	if _, err := DeserializeAs("", nil); err != ErrNoMemory {
		t.Errorf("%v", err)
	}
}

// A start that the system refuses memory, a process or a thread is a NoProcess,
// by the error itself and never by its text, and keeps that error.
func TestStartError(t *testing.T) {
	t.Parallel()
	for err, want := range map[error]bool{
		&os.PathError{Op: "fork/exec", Path: "p", Err: syscall.EAGAIN}:                  true,
		&os.PathError{Op: "fork/exec", Path: "p", Err: syscall.Errno(memoryCodes()[0])}: true,
		&os.PathError{Op: "fork/exec", Path: "p", Err: syscall.ENOENT}:                  false,
		&os.PathError{Op: "fork/exec", Path: "p", Err: syscall.EACCES}:                  false,
		os.NewSyscallError("pipe2", syscall.EMFILE):                                     false,
		errors.New("cannot allocate memory (os error 12)"):                              false,
	} {
		got := StartError(err)
		if Refused(got) != want || !errors.Is(got, err) || got.Error() != err.Error() {
			t.Errorf("%v: %T, want refused %t", err, got, want)
		}
	}
	if StartError(nil) != nil {
		t.Error("nil")
	}
}

// Refused is of a process's start or of the runtime's own refusal, wrapped or
// not. The same error of anything else isn't one.
func TestRefused(t *testing.T) {
	t.Parallel()
	for err, want := range map[error]bool{
		fmt.Errorf("x: %w", &NoProcess{syscall.EAGAIN}):                            true,
		fmt.Errorf("x: %w", ErrNoMemory):                                           true,
		&os.PathError{Op: "stat", Path: "p", Err: syscall.EAGAIN}:                  false,
		&os.PathError{Op: "stat", Path: "p", Err: syscall.Errno(memoryCodes()[0])}: false,
	} {
		if Refused(err) != want {
			t.Errorf("%v: %t", err, !want)
		}
	}
	if Refused(nil) {
		t.Error("nil")
	}
}

// A compile's error is the system's refusal only by how it ends: a name in the
// module may hold the same words.
func TestRefusedCompile(t *testing.T) {
	t.Parallel()
	refusal := fmt.Sprintf("(os error %d)", memoryCodes()[0])
	for text, want := range map[string]bool{
		"Cannot allocate buffer\n\nCaused by:\n    0: mmap failed\n    1: Cannot allocate memory " + refusal: true,
		"in function \"x " + refusal + "\": type mismatch":                                                   false,
		"type mismatch (at offset 0x12)":                                                                     false,
		"out of memory (failed to allocate 1691 bytes)":                                                      true,
		"bad name \"out of memory (failed to allocate 1 bytes)\"":                                            false,
		"bad name: out of memory (failed to allocate 1 bytes) is none":                                       false,
		"odd)": false,
		"":     false,
	} {
		if refusedCompile(errors.New(text)) != want {
			t.Errorf("%q: %t", text, !want)
		}
	}
	if refusedCompile(nil) {
		t.Error("nil")
	}
}

// A compile, and the compiled module's bytes, that the system refused memory is
// told as that, and not as a bad module.
func TestACompileRefusedMemory(t *testing.T) {
	// Not parallel: it changes newModule and serialize.
	wasm := watModule(t, 2, 0, checkReply, "")
	refusal := fmt.Errorf("mmap failed (os error %d)", memoryCodes()[0])
	defer func(was func(*wasmtime.Module) ([]byte, error)) { serialize = was }(serialize)
	serialize = func(*wasmtime.Module) ([]byte, error) { return nil, refusal }
	if _, err := CompileSerialized(wasm); !errors.Is(err, ErrNoMemory) {
		t.Errorf("its bytes: %v", err)
	}
	defer func(was func(*wasmtime.Engine, []byte) (*wasmtime.Module, error)) { newModule = was }(newModule)
	newModule = func(*wasmtime.Engine, []byte) (*wasmtime.Module, error) { return nil, refusal }
	if _, err := CompileSerialized(wasm); !errors.Is(err, ErrNoMemory) {
		t.Errorf("the compile: %v", err)
	}
}
