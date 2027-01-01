package arena

import (
	"encoding/binary"
	"fmt"

	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot/abi"
)

// checkTags refuses a module that has WebAssembly exceptions (tags, its own or
// imported), before the compiler sees it: without garbage-collected memory
// Wasmtime 48 refuses most of what needs it, but crashes on a handler for a
// tag. It also refuses an import that is no function, which ends the part of
// the imports it can read. Of a module it can't read it says nothing: that is
// the compiler's to say.
func checkTags(wasm []byte) error {
	const imports, tags = 2, 13 // the sections' ids
	const function, tag = 0, 4  // an import's kinds
	r := reader{b: wasm}
	r.take(8) // the header
	for len(r.b) > 0 && !r.bad {
		id, s := r.take(1), reader{b: r.take(r.number())}
		switch {
		case r.bad:
		case id[0] == tags:
			return errCollected
		case id[0] == imports:
			for n := s.number(); n > 0; n-- {
				module, name, kind := s.take(s.number()), s.take(s.number()), s.take(1)
				if s.bad {
					return nil
				}
				if kind[0] == tag {
					return errCollected
				}
				if kind[0] != function {
					return importError(string(module), string(name))
				}
				s.number() // its type
			}
		}
	}
	return nil
}

func importError(module, name string) error {
	return fmt.Errorf("arena: the module imports %s.%s; a bot may import only WASI preview 1 (%s) and %s.%s",
		shown(module), shown(name), wasiModule, abi.ImportModule, abi.ImportRand)
}

// reader reads a module's bytes. Past their end it is bad, and gives nothing.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) take(n uint64) []byte {
	if r.bad || n > uint64(len(r.b)) {
		r.bad, r.b = true, nil
		return nil
	}
	p := r.b[:n]
	r.b = r.b[n:]
	return p
}

func (r *reader) number() uint64 {
	n, k := binary.Uvarint(r.b)
	if k <= 0 {
		r.bad = true
	}
	r.take(uint64(max(k, 0)))
	return n
}
