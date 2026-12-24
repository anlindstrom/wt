package retire

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
)

// The ways a plain push of the kept copy reaches a remote branch, as --json
// names them.
const (
	// ViaSameName is the kept name on the remote a plain push goes to.
	ViaSameName = "sameName"
	// ViaRefspec is a remote.<name>.push refspec.
	ViaRefspec = "refspec"
)

// ProblemStaleForcedPush is a plain git push from the kept copy that would
// force its way over a remote branch that has moved on. The settings are the
// remote's, shared by every checkout, so wt does not change them: nothing is
// renamed or removed, and no --force goes past it.
const ProblemStaleForcedPush = "staleForcedPush"

// ProblemStaleRoutesUnknown is a push setting git could not read: where the
// kept copy would push, and whether a refspec forces it, is not known. No
// --force goes past it.
const ProblemStaleRoutesUnknown = "staleRoutesUnknown"

// StaleRoute is one way the kept copy of a branch could push to a remote
// branch that holds commits it lacks, as last fetched.
type StaleRoute struct {
	// Ref is the remote branch as a person says it, "origin/feat".
	Ref string
	// Tip is the commit the comparison read there.
	Tip string
	// Via is one of the Via* values; Refspec the remote.<name>.push setting
	// for ViaRefspec, as "remote.origin.push=+HEAD:refs/heads/feat".
	Via, Refspec string
	// Forces is a refspec with +: a plain push goes over a remote that has
	// moved on without anyone forcing it.
	Forces bool
}

// readStale reads where the kept copy would push.
func (p *Plan) readStale(ctx *kit.Context) {
	var err error
	if p.Stale, err = staleRoutes(ctx, p.Branch, p.KeepAs); err != nil {
		p.StaleError = kit.OneLine(git.Reason(err))
	}
}

// staleRoutes reads where the kept copy of branch, named keep, would push, as
// git applies its configuration, and which of those remote branches hold
// commits the branch lacks. Nothing is fetched or written; a destination with
// no remote-tracking ref is not compared. unread is the first setting or ref
// git could not read: the routes are then not all of them.
func staleRoutes(ctx *kit.Context, branch, keep string) (routes []StaleRoute, unread error) {
	main := ctx.Repo.MainRoot
	failed := func(err error) {
		if unread == nil {
			unread = err
		}
	}
	values := func(key string) []string {
		vals, err := configValues(main, key)
		if err != nil {
			failed(err)
		}
		return vals
	}
	value := func(key string) string {
		if vals := values(key); len(vals) > 0 {
			return vals[len(vals)-1]
		}
		return ""
	}
	pushDefault := cmp.Or(value("push.default"), "simple")
	pushRemote := cmp.Or(value("branch."+branch+".pushRemote"), value("remote.pushDefault"), "origin")

	// stale compares a remote branch with the local one, as last fetched.
	stale := func(remote, name string) (ref, tip string, ok bool) {
		full := "refs/remotes/" + remote + "/" + name
		tip, there, err := ctx.Repo.ResolveRef(full)
		if err != nil {
			failed(err)
		}
		if err != nil || !there {
			return "", "", false
		}
		n, ok := ctx.Repo.CommitsAhead(full, "refs/heads/"+branch)
		return remote + "/" + name, tip, ok && n > 0
	}
	specs := values("remote." + pushRemote + ".push")
	for _, spec := range specs {
		if dest, forces, ok := refspecDest(spec, keep); ok {
			if ref, tip, stl := stale(pushRemote, dest); stl {
				routes = append(routes, StaleRoute{Ref: ref, Tip: tip, Via: ViaRefspec, Forces: forces,
					Refspec: "remote." + pushRemote + ".push=" + spec})
			}
		}
	}
	// With a refspec configured, push.default is not read at all.
	if len(specs) == 0 && slices.Contains([]string{"simple", "current", "matching"}, pushDefault) {
		if ref, tip, ok := stale(pushRemote, keep); ok {
			routes = append(routes, StaleRoute{Ref: ref, Tip: tip, Via: ViaSameName})
		}
	}
	return routes, unread
}

// configValues is every value git reads for a key, from every scope it reads;
// none when it has none, and an error when git could not read it.
func configValues(dir, key string) ([]string, error) {
	out, err := git.Exec(git.Opts{Dir: dir}, "config", "--get-all", key)
	if _, err := git.Answer(err, 1); err != nil {
		return nil, err
	}
	var vals []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			vals = append(vals, l)
		}
	}
	return vals, nil
}

// refspecDest is the remote branch a push refspec sends the branch keep,
// checked out, to: the source may be HEAD, the branch or a pattern that
// matches it. forces is a leading +.
func refspecDest(spec, keep string) (dest string, forces, ok bool) {
	forces = strings.HasPrefix(spec, "+")
	spec = strings.TrimPrefix(spec, "+")
	src, dst, hasDst := strings.Cut(spec, ":")
	if src == "" && hasDst && dst == "" {
		return keep, forces, true // ":", matching: every branch to the same name there
	}
	if src == "" || (hasDst && dst == "") {
		return "", false, false // a delete, or nothing
	}
	full := func(name string) string {
		if strings.HasPrefix(name, "refs/") {
			return name
		}
		return "refs/heads/" + name
	}
	head := src == "HEAD" || src == "@"
	// A source is any revision; one read from HEAD, such as HEAD~0 or @^{},
	// pushes from the kept copy once it is checked out. git wants a
	// destination for it.
	if !head && headRevision(src) {
		if !hasDst {
			return "", false, false
		}
		head = true
	}
	if !hasDst {
		dst = src
		if head {
			dst = keep
		}
	}
	var to string
	switch {
	case head:
		to = full(dst)
	case strings.Contains(src, "*"):
		pre, post, _ := strings.Cut(full(src), "*")
		b := "refs/heads/" + keep
		if !strings.HasPrefix(b, pre) || !strings.HasSuffix(b, post) || len(b) < len(pre)+len(post) {
			return "", false, false
		}
		to = strings.Replace(full(dst), "*", b[len(pre):len(b)-len(post)], 1)
	case full(src) == "refs/heads/"+keep:
		to = full(dst)
	default:
		return "", false, false
	}
	dest, ok = strings.CutPrefix(to, "refs/heads/")
	return dest, forces, ok && dest != ""
}

// headRevision is a revision read from HEAD: HEAD or @ followed by ~, ^ or @.
func headRevision(src string) bool {
	for _, h := range []string{"HEAD", "@"} {
		if rest, ok := strings.CutPrefix(src, h); ok && rest != "" && strings.ContainsRune("~^@", rune(rest[0])) {
			return true
		}
	}
	return false
}

// staleRefusal is the routes that would force a push over a remote branch
// that has moved on, in words: nothing is changed, and the way out is named.
func staleRefusal(routes []StaleRoute, keep string) string {
	var out []string
	for _, r := range routes {
		if r.Forces {
			out = append(out, fmt.Sprintf("%s would force a plain git push from the kept copy %s over %s, which has moved on; "+
				"nothing was changed: delete the branch with git branch -D after checking it is an old copy, or remove that refspec",
				r.Refspec, keep, r.Ref))
		}
	}
	return strings.Join(out, "; ")
}

// staleLines say each route the kept copy has, to be printed one to a line:
// git refuses a push there unless forced.
func staleLines(routes []StaleRoute, keep string) []string {
	var out []string
	for _, r := range routes {
		switch {
		case r.Via == ViaSameName:
			out = append(out, fmt.Sprintf("a plain git push from %s goes to %s, which has moved on; git refuses it unless forced",
				keep, r.Ref))
		case r.Via == ViaRefspec && !r.Forces:
			key, _, _ := strings.Cut(r.Refspec, "=")
			out = append(out, fmt.Sprintf("%s sends %s to %s, which has moved on; git refuses it unless forced",
				key, keep, r.Ref))
		}
	}
	return out
}
