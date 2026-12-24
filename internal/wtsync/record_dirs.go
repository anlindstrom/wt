package wtsync

import (
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The directories of the common git dir that keep one record per run or per
// branch.
const (
	stackRecordDir = "wt-sync-stack"       // <epoch>.json; <epoch>.alone beside it is no record
	pushRecordDir  = "wt-sync-push"        // <branch>.json
	owedDir        = "wt-sync-owed"        // <branch>.json
	owedBeforeDir  = "wt-sync-owed-before" // <branch>.json
)

// recordPath is the file of the record name in dir: the name path-escaped, as
// a branch may hold slashes.
func recordPath(mainRoot, dir, name string) (string, error) {
	common, err := commonDir(mainRoot)
	if err != nil {
		return "", err
	}
	return filepath.Join(common, dir, url.PathEscape(name)+".json"), nil
}

// recordNames is the name of every record in dir, as recordPath takes it;
// none when the directory is not there. A file named otherwise is no record
// wt wrote.
func recordNames(mainRoot, dir string) ([]string, error) {
	common, err := commonDir(mainRoot)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(common, dir))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		escaped, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() {
			continue
		}
		if name, err := url.PathUnescape(escaped); err == nil && url.PathEscape(name) == escaped {
			names = append(names, name)
		}
	}
	return names, nil
}

// stackRecordEpochs is the epoch of every run that keeps a stack record.
func stackRecordEpochs(mainRoot string) ([]int64, error) {
	names, err := recordNames(mainRoot, stackRecordDir)
	if err != nil {
		return nil, err
	}
	var epochs []int64
	for _, name := range names {
		if epoch, perr := strconv.ParseInt(name, 10, 64); perr == nil {
			epochs = append(epochs, epoch)
		}
	}
	return epochs, nil
}
