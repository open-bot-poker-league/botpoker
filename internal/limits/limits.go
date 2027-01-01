// Package limits holds the sizes a published bot must keep within, and the
// shape of a league table. The CLI checks them before it uploads or plays;
// the server checks them again on every upload. Nothing else keeps its own
// copy of these numbers.
package limits

import (
	"encoding/json"
	"time"
)

const (
	// WasmBytes is the most a bot's wasm module may weigh.
	WasmBytes = 64 << 20
	// DataBytes is the most a bot's data files may weigh, all together.
	DataBytes = 1 << 30
	// MemoryBytes is the most a bot may hold at a table, its memory and its
	// data files together.
	MemoryBytes = 1 << 30
	// DataFiles is the most data files a bot may have.
	DataFiles = 1000
	// PathBytes is the longest a data file's path may be, in bytes.
	PathBytes = 200
	// TarSlack is the most a bot's data.tar may weigh beyond its files'
	// bytes: headers, padding and the zeros after its end. The server
	// files no data.tar over it and a download over it is refused, so
	// every bot the server holds can be fetched.
	TarSlack = 16 << 20

	// A bot's code, as its wasm module's code sections have it: how many
	// functions, the most bytes in any one, its bytes in all, and the
	// locals its functions declare, all together. These limit the
	// module's shape (package wasmshape checks them, before anything
	// compiles it): they turn away at once modules that would be costly
	// to compile, but they don't bound the compile itself.
	Functions     = 50_000
	FunctionBytes = 256 << 10
	CodeBytes     = 16 << 20
	Locals        = 1_000_000
	// Its globals, and the bytes of its element sections, whose entries fill
	// its table and take a byte or more each. A copy of the bot keeps 16 bytes
	// for each global and may for each entry, which no memory limit counts, and
	// a compile takes about 2 KB for an entry.
	Globals      = 10_000
	ElementBytes = 256 << 10
	// And its imports: a copy keeps up to about 200 bytes for each, uncounted too.
	Imports = 1_000

	// botpoker compiles a bot in a process of its own (package
	// compilechild) on CompileThreads threads, and refuses the bot if the
	// compile takes longer than CompileSeconds or, on Linux, more than
	// CompileMemory of memory, or if the compiled module it sends back is
	// over CompiledBytes. The time limit holds everywhere but depends on
	// the computer (a slow or busy one compiles slower); the memory limit
	// only Linux enforces. On other systems only the threads, with
	// FunctionBytes, limit what a compile holds at once: one function a
	// thread. The costliest function found so far (call_indirect over and
	// over, under FunctionBytes) took 0.8 GB alone, so about 3.2 GB on 4
	// threads: a case measured, not a bound.
	CompileSeconds = 60
	CompileMemory  = 2 << 30
	CompileThreads = 4
	// The Starter Bots and a CPython bot compile to 3.9 to 4.9 times the
	// bytes of their code: CompiledBytes allows 16 times the most code a
	// module may have, and as much again as a whole module may weigh for
	// what else it carries (its data).
	CompiledBytes = 16*CodeBytes + WasmBytes
)

// TableDefenders is how many pool bots a league table seats beside the
// challenger: six seats in all.
const TableDefenders = 5

// A league session: the server issues SessionTables tables of
// SessionHands hands each, the same challenger and five defenders at
// every one, each table dealt from a seed of its own; botpoker plays them
// and returns each as it ends, a body of at most TableUploadBytes (one hand's
// nets is a line of six numbers: a 600-hand table is about 25 KB).
const (
	SessionTables    = 20
	SessionHands     = 600
	TableUploadBytes = 256 << 10
)

// SessionCooldown is how long after a table of theirs goes missing (given
// up, or expired) a coach waits to be issued another session.
const SessionCooldown = 30 * time.Minute

// BotRest is how long a bot rests after a league table where it failed is
// accepted: it can't start a session, and the draw leaves it out.
const BotRest = 30 * time.Minute

// FaultBytes is the most a chair's fault text may take in a returned
// league table, counted by FaultSize: the text as a JSON string, quotes
// and escapes included. The server keeps a session's returned tables in
// one record, each fault as such a string, so FaultBytes bounds what the
// faults take there whatever characters they hold: at most SessionTables
// x 6 chairs x FaultBytes, 240 KiB. botpoker cuts a longer text to fit
// and keeps the whole of it in the run's files.
const FaultBytes = 2 << 10

// FaultSize is fault's size as FaultBytes counts it.
func FaultSize(fault string) int {
	b, _ := json.Marshal(fault) // a string always encodes
	return len(b)
}

// BigBlind is a table's big blind, in chips: results are counted in big
// blinds per 100 hands.
const BigBlind = 100

// SeatChips is the most chips a seat has in play in a hand at a table (400
// big blinds): what a seat holds beyond it is moved off the table before the
// deal. So it is also the most a seat can lose in a hand, and the most it can
// win from each other seat.
const SeatChips = 400 * BigBlind

// OldestBotSDK is the oldest botpoker whose published bots this one
// loads. A league session never draws a bot published by an older one
// (its Bot.SDK says which); a bot whose botpoker is not known is drawn.
const OldestBotSDK = "0.1.0"

// A feedback message (botpoker feedback, the server's POST /v1/feedback):
// its text, at most FeedbackTextBytes (UTF-8); each of its other short
// fields (SDK version, system, coach) at most FeedbackFieldBytes; the
// whole request, the run summary it may carry included, at most
// FeedbackBytes. The server takes at most FeedbackPerHour messages an
// hour from one address.
const (
	FeedbackTextBytes  = 4 << 10
	FeedbackFieldBytes = 200
	FeedbackBytes      = 16 << 10
	FeedbackPerHour    = 10
)

// ResultsBytes is the most botpoker reads of a run's results.json on this
// computer (botpoker report, and the scores botpoker feedback --run
// attaches), and only a regular file is read: a FIFO or a device named
// results.json is refused before a byte of it is read. A run's
// results are kilobytes: about 6 KB for a 10,000-hand starter run; a
// league run's grow by about half a kilobyte for each pool bot it skips.
// It is not a limit on what is sent: a feedback message is FeedbackBytes
// whatever the file it was taken from.
const ResultsBytes = 16 << 20

// The server answers at most CoachNameChecks coach-name checks (the
// sign-up page's GET /v1/coach-names/{name}, sent as the coach types) in
// CoachNameMinutes from one address. The page sends at most one per
// keystroke, and only for a name of 3 to 24 characters: 22 for a whole
// name typed a key at a time with a pause after each, so five such names
// fit. Sign-up itself is not limited: it checks the name again.
const (
	CoachNameChecks  = 120
	CoachNameMinutes = 10
)

// LabelRunes is the most characters a published bot's name may have, and
// the most its version may have (package botlabel checks both). 40 fits a
// whole git commit id as a version, and keeps a listing of bots (a name, a
// version and a short fingerprint) within a 100-column terminal.
const LabelRunes = 40

// TeamCoach is the reserved coach name allowed more than one bot at a
// league table. The pool and stored bot records both carry this name.
const TeamCoach = "OBPL Team"
