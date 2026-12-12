package syncrun_test

import (
	"errors"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/syncrun"
)

func TestStackIsPushableOnlyWhenItsFinishVerifiedIt(t *testing.T) {
	t.Parallel()
	why, held := "the content changed", "dirty"
	for name, c := range map[string]struct {
		stack *syncrun.Stack
		err   error
		want  bool
	}{
		"no stack":       {},
		"finish failed":  {stack: &syncrun.Stack{}, err: errors.New("side branch")},
		"guard refused":  {stack: &syncrun.Stack{Refusal: &why}},
		"line restored":  {stack: &syncrun.Stack{Restored: true}},
		"layers held":    {stack: &syncrun.Stack{Layers: []syncrun.StackLayer{{Held: &held}}}, want: true},
		"nothing to say": {stack: &syncrun.Stack{}, want: true},
	} {
		var run *syncrun.StackRun
		if c.stack != nil {
			run = &syncrun.StackRun{Report: c.stack}
		}
		if got := run.Pushable(c.err); got != c.want {
			t.Errorf("%s: pushable %v, want %v", name, got, c.want)
		}
	}
}
