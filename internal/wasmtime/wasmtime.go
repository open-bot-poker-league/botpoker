// Package wasmtime is the WebAssembly runtime bots run in: the names this
// repository uses of wasmtime-go, the Go binding of Wasmtime. Every other
// package imports the runtime from here, so this file and go.mod alone say
// which one it is.
//
// It is our copy of the Bytecode Alliance's binding, with the official
// libraries of a newer Wasmtime than upstream's has: its CHANGES.md says what
// differs. The import path ends in Wasmtime's major version, so another major
// version is another path. Each has its own fixes: the test here says which
// versions are recent enough.
package wasmtime

import (
	"reflect"

	"github.com/open-bot-poker-league/wasmtime-go/v48"
)

// The binding's types.
type (
	Caller     = wasmtime.Caller
	Config     = wasmtime.Config
	Engine     = wasmtime.Engine
	ExternType = wasmtime.ExternType
	Func       = wasmtime.Func
	FuncType   = wasmtime.FuncType
	Linker     = wasmtime.Linker
	Memory     = wasmtime.Memory
	Module     = wasmtime.Module
	Store      = wasmtime.Store
	Trap       = wasmtime.Trap
	Val        = wasmtime.Val
	ValType    = wasmtime.ValType
)

// The kinds of a wasm value, and the traps told apart by code.
const (
	KindI32 = wasmtime.KindI32
	KindI64 = wasmtime.KindI64
	KindF32 = wasmtime.KindF32
	KindF64 = wasmtime.KindF64

	Interrupt = wasmtime.Interrupt
	OutOfFuel = wasmtime.OutOfFuel
)

// The binding's functions.
var (
	ModuleValidate       = wasmtime.ModuleValidate
	NewConfig            = wasmtime.NewConfig
	NewEngine            = wasmtime.NewEngine
	NewEngineWithConfig  = wasmtime.NewEngineWithConfig
	NewFuncType          = wasmtime.NewFuncType
	NewLinker            = wasmtime.NewLinker
	NewModule            = wasmtime.NewModule
	NewModuleDeserialize = wasmtime.NewModuleDeserialize
	NewStoreWithData     = wasmtime.NewStoreWithData
	NewTrap              = wasmtime.NewTrap
	NewValType           = wasmtime.NewValType
	ValI32               = wasmtime.ValI32
	ValI64               = wasmtime.ValI64
	Wat2Wasm             = wasmtime.Wat2Wasm
)

// Path is the binding's module path, by which a program's build info names
// its version and checksum.
var Path = reflect.TypeFor[Engine]().PkgPath()
