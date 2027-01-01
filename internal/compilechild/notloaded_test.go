package compilechild

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
)

// An answer that does not load is this computer's trouble, and one it has no
// memory for says so and what to do.
func TestAnAnswerThereIsNoMemoryFor(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err  error
		want string
	}{
		{arena.ErrNoMemory, "compile this program: this computer has too little free memory to load the compiled bot. No bot is to blame. Close other programs first"},
		{errors.New("odd"), "compile this program: the compiled module it sent back does not load: odd"},
	} {
		if err := notLoaded(c.err); err.Error() != c.want || !errors.As(err, new(*fs.PathError)) {
			t.Errorf("%v, want %s", err, c.want)
		}
	}
}

// Compile says so of its own child's answer.
func TestCompileWithoutMemoryForTheAnswer(t *testing.T) {
	// Not parallel: it changes deserialize.
	defer func(was func(_, _ []byte) (*arena.Program, error)) { deserialize = was }(deserialize)
	deserialize = func(_, _ []byte) (*arena.Program, error) { return nil, arena.ErrNoMemory }
	if _, err := Compile(t.Context(), example(t)); err == nil || err.Error() != notLoaded(arena.ErrNoMemory).Error() {
		t.Errorf("%v", err)
	}
}

// The child tells a compile that was refused memory from a module it refuses,
// whose words it gives as they are.
func TestTheChildSaysThatItGotNoMemory(t *testing.T) {
	// Not parallel: it changes compileSerialized.
	defer func(was func([]byte) ([]byte, error)) { compileSerialized = was }(compileSerialized)
	for err, want := range map[error]int{
		fmt.Errorf("arena: compiling the module: %w", arena.ErrNoMemory): starved,
		errors.New("arena: no bot"):                                      refused,
	} {
		compileSerialized = func([]byte) ([]byte, error) { return nil, err }
		var out, errw strings.Builder
		if got := compileFor(strings.NewReader(""), &out, &errw); got != want || out.Len() != 0 || want == refused && errw.String() != err.Error() {
			t.Errorf("%v: exit %d, want %d; %q", err, got, want, errw.String())
		}
	}
}
