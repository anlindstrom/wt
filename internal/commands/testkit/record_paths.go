package testkit

import (
	"net/url"
	"path/filepath"
	"strconv"
)

// The files a run keeps in the repository at main, for the tests that read,
// break or age one.

// OwedRecordPath is the record of the steps branch owes.
func OwedRecordPath(main, branch string) string {
	return filepath.Join(main, ".git", "wt-sync-owed", url.PathEscape(branch)+".json")
}

// PushRecordPath is the record of what the stack on branch has left to push.
func PushRecordPath(main, branch string) string {
	return filepath.Join(main, ".git", "wt-sync-push", url.PathEscape(branch)+".json")
}

// StackRecordPath is the record of the stack run of epoch.
func StackRecordPath(main string, epoch int64) string {
	return filepath.Join(main, ".git", "wt-sync-stack", strconv.FormatInt(epoch, 10)+".json")
}
