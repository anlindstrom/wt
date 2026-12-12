package wtsync

import "fmt"

// Format is a durable record's version. 0 is a record written before formats
// were kept.
type Format int

const (
	stateFormat Format = 1 // wt-sync-state.json
	stackFormat Format = 1 // wt-sync-stack/<epoch>.json
	pushFormat  Format = 1 // wt-sync-push/<branch>.json
	owedFormat  Format = 1 // wt-sync-owed/<branch>.json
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
