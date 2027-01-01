// Package wasmshape reads a WebAssembly module's outline without
// compiling it, and refuses one that is past limits.Functions,
// limits.FunctionBytes, limits.CodeBytes or limits.Locals: the shapes
// that cost the most to compile, turned away before any compile; or that
// is past limits.Imports, limits.Globals or limits.ElementBytes, which
// each copy of the bot would hold in memory that no limit counts. They
// don't bound a compile; package compilechild does. It reads the
// module's framing (the header and each section's size), how many
// imports and globals its sections have, its code
// sections' function sizes and each function's local declarations,
// nothing more: a module it passes is not thereby valid, which is for
// the compiler to say.
package wasmshape

import (
	"errors"
	"fmt"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
)

// ErrMalformed is wrapped by the error for bytes that are not a
// WebAssembly module's framing: no module header, a section's size past
// the module's end, or a code section whose functions do not fill it.
var ErrMalformed = errors.New("not a WebAssembly module")

// OverLimit is the error for a module past one of the limits.
type OverLimit struct {
	What  string // one of the names below
	Got   uint64 // the module's number, as far as it was read
	Limit uint64
}

// The limits an OverLimit names, by their names in package limits.
const (
	Functions     = "Functions"
	FunctionBytes = "FunctionBytes"
	CodeBytes     = "CodeBytes"
	Locals        = "Locals"
	Imports       = "Imports"
	Globals       = "Globals"
	ElementBytes  = "ElementBytes"
)

func (e *OverLimit) Error() string {
	var s string
	switch e.What {
	case Functions:
		s = fmt.Sprintf("has %d functions, over the limit of %d", e.Got, e.Limit)
	case FunctionBytes:
		s = fmt.Sprintf("has a function of %d bytes, over the limit of %d bytes in one function", e.Got, e.Limit)
	case CodeBytes:
		s = fmt.Sprintf("has %d bytes of code, over the limit of %d", e.Got, e.Limit)
	case Imports:
		s = fmt.Sprintf("has %d imports, over the limit of %d", e.Got, e.Limit)
	case Globals:
		s = fmt.Sprintf("has %d global variables, over the limit of %d", e.Got, e.Limit)
	case ElementBytes:
		s = fmt.Sprintf("has %d bytes of element segments, which fill its function table, over the limit of %d", e.Got, e.Limit)
	default:
		s = fmt.Sprintf("declares %d local variables, over the limit of %d in all", e.Got, e.Limit)
	}
	return "the module " + s + " (the limits are under File and compile limits in docs/runtime.md)"
}

// Check is nil if wasm's code is within the limits, else why not
// (*OverLimit, or an error wrapping ErrMalformed).
func Check(wasm []byte) error {
	var c Checker
	c.Write(wasm)
	return c.Close()
}

// header is a module's first eight bytes: the magic and version 1.
const header = "\x00asm\x01\x00\x00\x00"

// The Checker's states: what the next byte is.
const (
	sectionID   = iota // a section's id
	sectionSize        // its size, a LEB128
	skipping           // a section's bytes, not read
	itemCount          // the import or the global section's count
	codeCount          // the code section's function count
	bodySize           // a function's size
	localGroups        // how many groups of locals the function declares
	localCount         // a group's count
	localType          // its type
	heapType           // the heap type of a (ref ...) local, a signed LEB128
	body               // the rest of the function, not read
)

// Checker checks a module written to it a piece at a time, as Check
// does: for a module streamed in, held nowhere. Write fails once the
// module is refused; Close says whether the whole of it passed.
type Checker struct {
	err     error
	head    int    // bytes of the header read
	state   int    // what the next byte is
	id      byte   // the section being read
	n       uint64 // the LEB128 being read
	shift   uint   // its bits read so far
	left    uint64 // bytes left in the code section
	skip    uint64 // bytes left to skip: of a section, or of a function
	bodies  uint64 // functions left to read in the code section
	groups  uint64 // groups of locals left to read in the function
	funcs   uint64 // functions seen
	code    uint64 // code section bytes seen
	locals  uint64 // locals declared
	global  uint64 // globals declared
	imports uint64 // imports declared
	elems   uint64 // element section bytes seen
}

// Write reads p, the module's next bytes. Its error is the Checker's
// refusal, once there is one.
func (c *Checker) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 && c.err == nil {
		if c.head < len(header) {
			k := min(len(header)-c.head, len(p))
			if string(p[:k]) != header[c.head:c.head+k] {
				c.err = fmt.Errorf("%w: it does not start with a version 1 module header", ErrMalformed)
				break
			}
			c.head += k
			p = p[k:]
			continue
		}
		switch c.state {
		case sectionID:
			c.id, p = p[0], p[1:]
			c.state, c.n, c.shift = sectionSize, 0, 0
		case sectionSize:
			v, done := c.leb(p[0])
			p = p[1:]
			if !done {
				continue
			}
			if c.id == 10 {
				c.code += v
				if c.code > limits.CodeBytes {
					c.err = &OverLimit{CodeBytes, c.code, limits.CodeBytes}
					break
				}
				c.left, c.state, c.n, c.shift = v, codeCount, 0, 0
				if v == 0 {
					c.err = fmt.Errorf("%w: an empty code section", ErrMalformed)
				}
				break
			}
			c.skip, c.state = v, skipping
			if v == 0 {
				c.state = sectionID
				break
			}
			switch c.id {
			case 2, 6:
				c.state, c.n, c.shift = itemCount, 0, 0
			case 9:
				c.elems += v
				if c.elems > limits.ElementBytes {
					c.err = &OverLimit{ElementBytes, c.elems, limits.ElementBytes}
				}
			}
		case itemCount:
			if c.skip == 0 {
				c.err = fmt.Errorf("%w: section %d ends inside its count", ErrMalformed, c.id)
				break
			}
			c.skip--
			v, done := c.leb(p[0])
			p = p[1:]
			if !done {
				continue
			}
			if c.id == 2 {
				c.imports += v
				if c.imports > limits.Imports {
					c.err = &OverLimit{Imports, c.imports, limits.Imports}
					break
				}
			} else {
				c.global += v
				if c.global > limits.Globals {
					c.err = &OverLimit{Globals, c.global, limits.Globals}
					break
				}
			}
			c.state = skipping
			if c.skip == 0 {
				c.state = sectionID
			}
		case skipping, body:
			k := min(c.skip, uint64(len(p)))
			c.skip -= k
			p = p[k:]
			if c.skip > 0 {
				continue
			}
			if c.state == skipping {
				c.state = sectionID
				continue
			}
			c.bodies--
			c.next()
		case codeCount, bodySize:
			if c.left == 0 {
				c.err = fmt.Errorf("%w: the code section ends inside a function's size", ErrMalformed)
				break
			}
			c.left--
			v, done := c.leb(p[0])
			p = p[1:]
			if !done {
				continue
			}
			if c.state == codeCount {
				c.funcs += v
				if c.funcs > limits.Functions {
					c.err = &OverLimit{Functions, c.funcs, limits.Functions}
					break
				}
				c.bodies = v
				c.next()
				continue
			}
			if v > limits.FunctionBytes {
				c.err = &OverLimit{FunctionBytes, v, limits.FunctionBytes}
				break
			}
			if v > c.left {
				c.err = fmt.Errorf("%w: a function runs past the code section's end", ErrMalformed)
				break
			}
			c.left -= v
			c.skip, c.state, c.n, c.shift = v, localGroups, 0, 0
		case localGroups, localCount, localType, heapType:
			if c.skip == 0 {
				c.err = fmt.Errorf("%w: a function ends inside its locals", ErrMalformed)
				break
			}
			c.skip--
			b := p[0]
			p = p[1:]
			c.local(b)
		}
	}
	if c.err != nil {
		return n - len(p), c.err
	}
	return n, nil
}

// local reads b, the next byte of a function's local declarations: a
// count of groups, then each group's count and type.
func (c *Checker) local(b byte) {
	switch c.state {
	case localGroups, localCount:
		v, done := c.leb(b)
		if !done {
			return
		}
		if c.state == localGroups {
			c.groups = v
		} else {
			c.locals += v
			if c.locals > limits.Locals {
				c.err = &OverLimit{Locals, c.locals, limits.Locals}
				return
			}
			c.state = localType
			return
		}
	case localType:
		if b == 0x63 || b == 0x64 { // (ref null ht), (ref ht): a heap type follows
			c.state, c.shift = heapType, 0
			return
		}
		c.groups--
	case heapType:
		c.shift += 7
		if b&0x80 != 0 {
			if c.shift >= 35 {
				c.err = fmt.Errorf("%w: a heap type longer than 5 bytes", ErrMalformed)
			}
			return
		}
		c.groups--
	}
	if c.groups > 0 {
		c.state, c.n, c.shift = localCount, 0, 0
		return
	}
	c.state = body // the function's code
	if c.skip == 0 {
		c.bodies--
		c.next()
	}
}

// next moves past a function: to the next one's size, or out of the
// code section when its functions are all read and fill it.
func (c *Checker) next() {
	switch {
	case c.bodies > 0 && c.left > 0:
		c.state, c.n, c.shift = bodySize, 0, 0
	case c.bodies == 0 && c.left == 0:
		c.state = sectionID
	default:
		c.err = fmt.Errorf("%w: the code section's functions do not fill it", ErrMalformed)
	}
}

// leb takes the next byte of an unsigned LEB128 of at most 32 bits: the
// number and true once its last byte is read.
func (c *Checker) leb(b byte) (uint64, bool) {
	c.n |= uint64(b&0x7f) << c.shift
	c.shift += 7
	switch {
	case b&0x80 == 0 && c.n <= 0xffffffff:
		return c.n, true
	case b&0x80 == 0 || c.shift >= 35:
		c.err = fmt.Errorf("%w: a size that is not a 32-bit LEB128", ErrMalformed)
	}
	return 0, false
}

// Close is nil if the module written passed and ended where a section
// ends, else why not.
func (c *Checker) Close() error {
	if c.err == nil && (c.head < len(header) || c.state != sectionID || c.skip > 0) {
		c.err = fmt.Errorf("%w: it ends inside a section", ErrMalformed)
	}
	return c.err
}
