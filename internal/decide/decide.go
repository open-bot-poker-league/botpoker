// Package decide says what league, resume and abandon do next about the coach's
// league session: the one place that does. It has no disk, network or clock.
//
// A command asks the server for the open session, and for each session saved
// here that isn't known to be closed. It takes the step that Next gives, and,
// unless that is a stop, asks and calls Next again. A step that fails ends the
// command. status isn't here: it only shows what the others would decide by.
package decide

// Command is what the coach typed.
type Command int

const (
	League Command = iota
	Resume
	Abandon
)

// Here is what this computer has of a session.
type Here int

const (
	Missing    Here = iota
	Unreadable      // its database is here, but can't be read
	Saved
)

// Facts are what Next decides by.
type Facts struct {
	Command  Command
	Answered bool  // the server has answered all that was asked
	Closed   bool  // it says that a session Saved here has closed, and Settle wasn't tried on that one yet
	Open     *Open // the open session that this command is for, nil for none
	Did      Did
}

// Open is the open session.
type Open struct {
	Here   Here
	Unsent bool // Saved: finished tables that the server doesn't have, and hasn't refused in this command
	ToPlay bool // Saved: tables that this computer can play
}

// Did is what this command has tried already, whatever came of it.
type Did struct{ Send, Start, Play, Close bool }

// Take notes that step is taken. What an upload left unsent as the tables were
// played is sent once more, so Play takes Send back.
func (d *Did) Take(step Step) {
	switch step {
	case Start:
		d.Start = true
	case Send:
		d.Send = true
	case Play:
		d.Play, d.Send = true, false
	case Close:
		d.Close = true
	}
}

// Step is what to do.
type Step int

const (
	NoAnswer  Step = iota + 1 // stop: the server gives no clear answer
	Settle                    // save the server's word on each closed session, and report it
	Over                      // stop: none is open, and this command starts none, or none more
	Start                     // ask for a session
	IsOpen                    // stop: league starts none beside the open one
	Send                      // send each finished table
	Play                      // play the rest
	Close                     // close the session
	StaysOpen                 // stop: this command can't do more for the open session
)

// Next is the step to take. A command takes each at most once, but for Settle,
// once for each session, and Send, once more after Play.
func Next(f Facts) Step {
	o := f.Open
	switch {
	case !f.Answered:
		return NoAnswer
	case f.Closed:
		return Settle
	case o == nil && f.Command == League && !f.Did.Start:
		return Start
	case o == nil:
		return Over
	case f.Command == League && !f.Did.Start:
		return IsOpen
	}
	unsent := o.Here == Saved && o.Unsent
	switch {
	case unsent && !f.Did.Send:
		return Send
	case f.Command == Abandon && !unsent && !f.Did.Close:
		return Close
	case f.Command != Abandon && o.Here == Saved && o.ToPlay && !f.Did.Play:
		return Play
	}
	return StaysOpen
}
