package main

import (
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/admin"
)

// t3.json files out there hold this command as text, approved as it is: the
// command it names has to stay.
func TestTheCommandInT3JSONExists(t *testing.T) {
	words := strings.Fields(admin.T3CreateCommand)
	found, rest, err := newRootCmd().Find(words[1:])
	if err != nil || len(rest) > 0 || found.CommandPath() != admin.T3CreateCommand {
		t.Errorf("%q finds %q, %q, %v", admin.T3CreateCommand, found.CommandPath(), rest, err)
	}
}
