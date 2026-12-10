// Package status defines the statuses of a package and the moves allowed
// between them. It is the single place that knows the lifecycle.
//
// GO: every file starts with `package <name>`; all files in one folder share
// the same package. The folder `internal/` is special: code under it can only
// be imported from inside this module (the api), never from another one.
package status

// Status is the state of a package in its lifecycle.
//
// GO: `type Status string` creates a new type based on string. The compiler
// then refuses to mix it with plain strings by accident, while a quoted
// literal such as "vaulted" is still accepted where a Status is expected.
type Status string

// GO: a `const ( ... )` block declares several constants at once. A name that
// starts with a capital letter is exported (public): other packages can use
// `status.Uploaded`. A lower-case name is private to the package. There is no
// `public` or `private` keyword in Go.
const (
	// Uploaded: the encrypted file is stored; an encode job is queued.
	Uploaded Status = "uploaded"
	// Encoded: the codec produced the DNA design. A package only passes
	// through this status: the worker queues the write job in the same
	// transaction and moves it on to AwaitingWrite.
	Encoded Status = "encoded"
	// AwaitingWrite: a write job is queued for the lab. The lab must take it
	// and its operator must approve before anything is written.
	AwaitingWrite Status = "awaiting_write"
	// Written: the lab stored the sequence and sent back a first read.
	Written Status = "written"
	// Vaulted: the read was verified and the platform deleted its copies.
	Vaulted Status = "vaulted"
	// RecoveryRequested: the customer asked for the file back.
	RecoveryRequested Status = "recovery_requested"
	// Restored: the file was decoded, its checksum matched, and it waits to
	// be downloaded. After the download, or when its time is over, the copy
	// is deleted and the package returns to Vaulted.
	Restored Status = "restored"
	// Failed: a step before vaulting failed. Nothing leaves this status.
	// A failed recovery does not fail the package: it goes back to Vaulted,
	// and the outcome is kept on the recovery request.
	Failed Status = "failed"
)

// moves lists, for each status, the statuses it may move to.
//
// GO: `var` declares a variable; lower-case, so private to this package.
// `map[Status][]Status` is a map (a dictionary) from a Status to a slice (a
// list) of Status. The `{ key: value, ... }` form is a literal: the whole map
// written out in place.
var moves = map[Status][]Status{
	Uploaded:          {Encoded, Failed},
	Encoded:           {AwaitingWrite, Failed},
	AwaitingWrite:     {Written, Failed},
	Written:           {Vaulted, Failed},
	Vaulted:           {RecoveryRequested},
	RecoveryRequested: {Restored, Vaulted},
	// Restored lasts only while a download is waiting: once the file is
	// downloaded or its time is over, the package is back to Vaulted.
	Restored: {Vaulted, RecoveryRequested},
	Failed:   {},
}

// All returns every status, in lifecycle order.
//
// GO: `func Name(parameters) returnType`. Here there are no parameters and the
// function returns a slice of Status.
func All() []Status {
	return []Status{
		Uploaded, Encoded, AwaitingWrite, Written,
		Vaulted, RecoveryRequested, Restored, Failed,
	}
}

// Valid reports whether s is one of the known statuses.
func Valid(s Status) bool {
	// GO: reading a map returns two values: the value and whether the key was
	// present. `_` discards the one we do not need. `:=` declares a variable
	// and gives it a value, with the type worked out by the compiler.
	_, known := moves[s]
	return known
}

// CanMove reports whether a package may go from one status to another.
// Unknown statuses are always refused.
//
// GO: parameters of the same type can share it: `from, to Status`.
func CanMove(from, to Status) bool {
	// GO: `for _, x := range list` walks a list. Reading a key that is not in
	// the map gives an empty list, so an unknown `from` simply finds nothing.
	for _, allowed := range moves[from] {
		if allowed == to {
			return true
		}
	}
	return false
}
