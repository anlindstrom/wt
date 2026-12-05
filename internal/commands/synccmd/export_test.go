package synccmd

import "github.com/anlindstrom/wt/internal/wtsync"

// SetRereadOwn replaces the locked re-read of the own remotes until the
// returned function puts it back.
func SetRereadOwn(f func(*wtsync.Own) (*wtsync.Own, error)) func() {
	was := rereadOwn
	rereadOwn = f
	return func() { rereadOwn = was }
}
