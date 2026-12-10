package syncrun

import (
	"errors"
	"testing"
)

// A nil journal, the run without --json, records nothing and writes nothing.
func TestNilJournalsRecordNothing(t *testing.T) {
	t.Parallel()
	var j *RunJournal
	j.Fail(errors.New("x"))
	j.Finish()
	j.Interrupted("", "")
}

// fullDisk is a stdout that takes nothing.
type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

// A run whose result object could not be written did not succeed for the
// tool reading it: the run ends with that, not with nil. A run that failed
// anyway keeps its own error.
func TestARunWhoseObjectWasNotWrittenDoesNotEndClean(t *testing.T) {
	t.Parallel()
	err := Journaled(NewRunJournal(fullDisk{}), func() error { return nil })
	if err == nil || err.Error() != "the result object was not written: no space left on device" {
		t.Errorf("a run that succeeded: %v", err)
	}
	own := errors.New("the run's own")
	if err := Journaled(NewRunJournal(fullDisk{}), func() error { return own }); !errors.Is(err, own) {
		t.Errorf("a run that failed: %v", err)
	}
}
