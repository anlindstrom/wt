package wtsync

import "fmt"

// Format is a durable record's version. 0 is a record written before formats
// were kept.
type Format int

// The formats of the records a resume rewrites: State.Format and
// StackRecord.Format say who sets them.
const (
	StateFormat Format = 1 // wt-sync-state.json, of a rebase that stopped
	// settleFormat is wt-sync-state.json with a Settle. It is on disk while its
	// run works, and a wt that reads format 1 would take that run's lock.
	settleFormat Format = 2
	StackFormat  Format = 1 // wt-sync-stack/<epoch>.json
)

// The formats of the other records, set by their writers.
const (
	pushFormat Format = 1 // wt-sync-push/<branch>.json
	owedFormat Format = 1 // wt-sync-owed/<branch>.json
	// checksFormat is wt-sync-owed/<branch>.json with Checks, which block a push.
	checksFormat Format = 2
	// wt-sync-owed-before/<branch>.json
	owedBeforeFormat Format = 1
	// wt-sync-layer-end, in the rebase's own directory
	layerEndFormat Format = 1
)

// NewerError is a record a newer wt wrote: this build reads up to Reads.
type NewerError struct {
	File          string
	Format, Reads Format
}

func (e *NewerError) Error() string {
	return fmt.Sprintf("%s was written by a newer wt (format %d; this one reads up to %d): finish with that wt", e.File, e.Format, e.Reads)
}

// refuseNewer is a NewerError when format is above reads.
func refuseNewer(file string, format, reads Format) error {
	if format > reads {
		return &NewerError{File: file, Format: format, Reads: reads}
	}
	return nil
}
