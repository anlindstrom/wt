// Package refpins keeps what wt refs sweep, wt sweep and wt remove put aside
// under refs/wt-swept/: one folder per run, a pin per ref, the config of each
// branch beside its pin, and the run's metadata. It is a store below the
// commands: they pass in the wt version a run records and how long a network
// call may take.
package refpins

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/giturl"
	"github.com/anlindstrom/wt/internal/repo"
)

// SweptPrefix is where wt refs sweep pins what it sweeps, one folder per
// run, beside refs/wt-quarantine/ and refs/wt-sync/.
const SweptPrefix = "refs/wt-swept/"

// The kinds of ref wt refs sweeps, for --json.
const (
	RefBranch       = "branch"
	RefTag          = "tag"
	RefRemoteBranch = "remoteBranch"
	RefRemoteTag    = "remoteTag"
)

// refSpaces is the folder under a run each kind is pinned in.
var refSpaces = map[string]string{
	RefBranch: "heads", RefTag: "tags", RefRemoteBranch: "remote-heads", RefRemoteTag: "remote-tags",
}

// RemoteKind reports that the ref is on origin rather than here.
func RemoteKind(kind string) bool { return kind == RefRemoteBranch || kind == RefRemoteTag }

// refOf is the ref a kind and short name stand for, on the side it lives:
// refs/heads/<name> for a branch here and on origin alike.
func refOf(kind, name string) string {
	if kind == RefTag || kind == RefRemoteTag {
		return "refs/tags/" + name
	}
	return "refs/heads/" + name
}

// RefID is how --json and --only name a ref: the ref itself here, and
// origin:<ref> on origin.
func RefID(kind, name string) string {
	if RemoteKind(kind) {
		return "origin:" + refOf(kind, name)
	}
	return refOf(kind, name)
}

// PinOf is where a run pins one ref.
func PinOf(runID, kind, name string) string {
	return SweptPrefix + runID + "/" + refSpaces[kind] + "/" + name
}

// RunIDPattern is a run id: the UTC second the run began and four to 32 hex
// digits, 20260930T091500Z-3f2a. wt mints four; a caller naming its own run
// with --run-id may use more.
var RunIDPattern = regexp.MustCompile(`^([0-9]{8}T[0-9]{6}Z)-[0-9a-f]{4,32}$`)

// NewRunID names a sweep that is about to move something.
func NewRunID(now time.Time) string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return now.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(b)
}

// runTime is when a run began, read from its id.
func runTime(runID string) (time.Time, bool) {
	m := RunIDPattern.FindStringSubmatch(runID)
	if m == nil {
		return time.Time{}, false
	}
	t, err := time.Parse("20060102T150405Z", m[1])
	return t, err == nil
}

// SweptRef is one pin: the ref it holds, as the pin's path names it, and
// the object it holds.
type SweptRef struct {
	RunID, Kind, Name, Pin, Object string
	// ConfigOID is the blob at ConfigRef, "" for a branch that had no config,
	// or that an older wt pinned. Restoring says RestoringRef is there.
	ConfigOID string
	Restoring bool
}

// ID is how --json and --only name the ref.
func (s SweptRef) ID() string { return RefID(s.Kind, s.Name) }

// Ref is the ref the pin holds, on the side it lives.
func (s SweptRef) Ref() string { return refOf(s.Kind, s.Name) }

// parsePin reads a pin's path: its run, kind and short name. False for any
// other ref under refs/wt-swept/, a run's meta and a branch's config among
// them.
func parsePin(pin string) (SweptRef, bool) {
	rest, ok := strings.CutPrefix(pin, SweptPrefix)
	if !ok {
		return SweptRef{}, false
	}
	runID, rest, ok := strings.Cut(rest, "/")
	if !ok || !RunIDPattern.MatchString(runID) {
		return SweptRef{}, false
	}
	space, name, ok := strings.Cut(rest, "/")
	if !ok || name == "" {
		return SweptRef{}, false
	}
	for kind, s := range refSpaces {
		if s == space {
			return SweptRef{RunID: runID, Kind: kind, Name: name, Pin: pin}, true
		}
	}
	return SweptRef{}, false
}

// SweptRun is one run's pins, and its meta when it has one.
type SweptRun struct {
	RunID string
	// At is when the run began: its meta's sweptAt, else the time in its id.
	At   time.Time
	Refs []SweptRef
	// Meta is what the run wrote before it moved anything; nil when it has
	// none or it cannot be read. MetaOID is the blob, "" when there is none.
	Meta    *RunMeta
	MetaOID string
	// Strays is the config and restoring refs whose branch pin is gone.
	Strays []StrayRef
}

// ReadSwept is every run with anything left, oldest first, and each
// run's pins in ref order.
func ReadSwept(mainRoot string) ([]SweptRun, error) {
	lines, err := git.Lines(mainRoot, "for-each-ref", "--format=%(refname)%00%(objectname)", SweptPrefix)
	if err != nil {
		return nil, fmt.Errorf("could not read the pins under %s: %w", SweptPrefix, err)
	}
	byRun, beside := map[string]*SweptRun{}, map[string][]StrayRef{}
	var runs []*SweptRun
	run := func(id string) *SweptRun {
		r := byRun[id]
		if r == nil {
			at, _ := runTime(id)
			r = &SweptRun{RunID: id, At: at}
			byRun[id] = r
			runs = append(runs, r)
		}
		return r
	}
	for _, line := range lines {
		ref, oid, _ := strings.Cut(line, "\x00")
		if id, ok := metaRun(ref); ok {
			run(id).MetaOID = oid
			continue
		}
		if id, ok := configRun(ref); ok {
			run(id) // a run with nothing else left is still listed
			beside[id] = append(beside[id], StrayRef{Ref: ref, OID: oid})
			continue
		}
		s, ok := parsePin(ref)
		if !ok {
			continue
		}
		s.Object = oid
		r := run(s.RunID)
		r.Refs = append(r.Refs, s)
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].RunID < runs[j].RunID })
	out := make([]SweptRun, 0, len(runs))
	for _, r := range runs {
		r.attachConfig(beside[r.RunID])
		if r.MetaOID != "" {
			if m, err := readMeta(mainRoot, r.MetaOID); err == nil {
				r.Meta = m
				if m.SweptAt > 0 {
					r.At = time.Unix(m.SweptAt, 0).UTC()
				}
			}
		}
		out = append(out, *r)
	}
	return out, nil
}

// MetaRef is where a run keeps its meta.
func MetaRef(runID string) string { return SweptPrefix + runID + "/meta" }

// metaRun is the run a meta ref belongs to.
func metaRun(ref string) (string, bool) {
	rest, ok := strings.CutPrefix(ref, SweptPrefix)
	if !ok {
		return "", false
	}
	id, name, ok := strings.Cut(rest, "/")
	return id, ok && name == "meta" && RunIDPattern.MatchString(id)
}

// Endpoint is the one URL a run with --remote talks to origin through, as
// git resolves it for fetching and pushing alike, with its userinfo removed,
// and a digest of the whole URL.
type Endpoint struct {
	URL    string `json:"url"`
	Digest string `json:"digest"`
	// Raw is the effective URL itself, which every remote call is made
	// through; it is never printed or recorded.
	Raw string `json:"-"`
}

// ErrRemoteAmbiguous is an origin that does not fetch from and push to one
// and the same URL.
var ErrRemoteAmbiguous = errors.New("origin does not fetch from and push to one and the same URL, so what " +
	"--remote deletes there could not be told to have gone back to the same place")

// ErrRemoteCredentials is an origin URL that carries a secret. It names only
// the remote.
var ErrRemoteCredentials = errors.New("origin's URL contains a password or token; wt won't use it for " +
	"--remote. Store the credential with a credential helper instead")

// ResolveEndpoint reads origin's effective fetch and push URLs, insteadOf
// and pushInsteadOf applied, and requires them to be one URL with no
// secret in it.
func ResolveEndpoint(mainRoot string) (*Endpoint, error) {
	fetch, err := git.Lines(mainRoot, "remote", "get-url", "--all", "origin")
	if err != nil {
		return nil, fmt.Errorf("could not read origin's URLs: %s", git.Reason(err))
	}
	push, err := git.Lines(mainRoot, "remote", "get-url", "--push", "--all", "origin")
	if err != nil {
		return nil, fmt.Errorf("could not read origin's push URLs: %s", git.Reason(err))
	}
	if len(fetch) != 1 || len(push) != 1 || fetch[0] != push[0] {
		return nil, fmt.Errorf("%w (%d fetch and %d push URLs)", ErrRemoteAmbiguous, len(fetch), len(push))
	}
	u := fetch[0]
	if giturl.HasCredentials(u) {
		return nil, ErrRemoteCredentials
	}
	sum := sha256.Sum256([]byte(u))
	return &Endpoint{URL: giturl.Redacted(u), Digest: "sha256:" + hex.EncodeToString(sum[:]), Raw: u}, nil
}

// RunMeta is what a run writes before it moves anything, as a blob at
// refs/wt-swept/<runId>/meta: a blob, so no history graph shows it.
type RunMeta struct {
	RunID     string    `json:"runId"`
	Repo      string    `json:"repo"`
	SweptAt   int64     `json:"sweptAt"`
	Endpoint  *Endpoint `json:"endpoint"`
	WtVersion string    `json:"wtVersion"`
}

// WriteMeta creates a run's meta, only where nothing is.
func WriteMeta(mainRoot string, m RunMeta) error {
	blob, err := writeBlob(mainRoot, m)
	if err != nil {
		return fmt.Errorf("could not write the run's meta: %s", git.Reason(err))
	}
	if err := UpdateRefs(mainRoot, "wt refs sweep", "create "+MetaRef(m.RunID)+" "+blob); err != nil {
		return fmt.Errorf("could not write the run's meta: %s", git.Reason(err))
	}
	return nil
}

// readMeta reads a meta blob.
func readMeta(mainRoot, oid string) (*RunMeta, error) {
	var m RunMeta
	if err := readBlob(mainRoot, oid, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// writeBlob stores v as a JSON blob and returns its id.
func writeBlob(mainRoot string, v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	out, err := git.Exec(git.Opts{Dir: mainRoot, Stdin: bytes.NewReader(data)}, "hash-object", "-w", "--stdin")
	return strings.TrimSpace(string(out)), err
}

// readBlob reads a blob writeBlob stored into v.
func readBlob(mainRoot, oid string, v any) error {
	out, err := git.Exec(git.Opts{Dir: mainRoot}, "cat-file", "blob", oid)
	if err != nil {
		return err
	}
	return json.Unmarshal(out, v)
}

// RunTaken reports that something is under refs/wt-swept/<runId>/ already.
func RunTaken(mainRoot, runID string) (bool, error) {
	out, err := git.Run(mainRoot, "for-each-ref", "--count=1", "--format=%(refname)", SweptPrefix+runID+"/")
	if err != nil {
		return false, err
	}
	return out != "", nil
}

// UpdateRefs runs one update-ref transaction: every line goes, or none does.
func UpdateRefs(mainRoot, message string, lines ...string) error {
	in := "start\n" + strings.Join(lines, "\n") + "\nprepare\ncommit\n"
	_, err := git.Exec(git.Opts{Dir: mainRoot, Stdin: strings.NewReader(in)},
		"update-ref", "--no-deref", "-m", message, "--stdin")
	return err
}

// DeleteRefAt deletes ref only while it holds oid.
func DeleteRefAt(mainRoot, ref, oid string) error {
	_, err := git.Run(mainRoot, "update-ref", "--no-deref", "-m", "wt refs", "-d", ref, oid)
	return err
}

// DeletePin deletes a pin and the config pinned with it in one transaction,
// only while both hold what s read. with is further update-ref commands of
// that transaction: the pin goes only when they succeed.
func DeletePin(mainRoot string, s SweptRef, with ...string) error {
	lines := append([]string{"delete " + s.Pin + " " + s.Object}, with...)
	if s.ConfigOID != "" {
		lines = append(lines, "delete "+ConfigRef(s.RunID, s.Name)+" "+s.ConfigOID)
	}
	if s.Restoring {
		lines = append(lines, "delete "+RestoringRef(s.RunID, s.Name))
	}
	return UpdateRefs(mainRoot, "wt refs", lines...)
}

// ReadRemoteRefs is origin's branches and tags, at url, by full ref name. It
// gives up after timeout; zero is git.GitTimeout.
func ReadRemoteRefs(mainRoot, url string, timeout time.Duration) (map[string]git.RemoteRef, error) {
	refs, err := git.LsRemote(mainRoot, url, timeout)
	if err != nil {
		return nil, fmt.Errorf("could not list origin's refs: %s", git.Reason(err))
	}
	byName := map[string]git.RemoteRef{}
	for _, r := range refs {
		if strings.HasPrefix(r.Name, "refs/heads/") || strings.HasPrefix(r.Name, "refs/tags/") {
			byName[r.Name] = r
		}
	}
	return byName, nil
}

// RemoteValue is what origin, at url, holds at one ref now; ok is false
// when it has no such ref.
func RemoteValue(mainRoot, url, ref string, timeout time.Duration) (string, bool, error) {
	refs, err := git.LsRemote(mainRoot, url, timeout, ref)
	if err != nil {
		return "", false, fmt.Errorf("could not ask origin about %s: %s", ref, git.Reason(err))
	}
	for _, r := range refs {
		if r.Name == ref {
			return r.ID, true, nil
		}
	}
	return "", false, nil
}

// ObjectInfo is what wt reads out of a commit or a tag object.
type ObjectInfo struct {
	Type    string // commit, tag, tree, blob; "" when the object is not here
	Target  string // a tag's object
	Time    int64  // a commit's committer time, a tag's tagger time; 0 when none
	Subject string
}

// ReadObjects reads each object in one cat-file --batch: its type, what a
// tag points at, its date and its subject. An object that is not here comes
// back with no type.
func ReadObjects(mainRoot string, oids []string) (map[string]ObjectInfo, error) {
	out := map[string]ObjectInfo{}
	var in strings.Builder
	var want []string
	for _, oid := range oids {
		if _, seen := out[oid]; seen || oid == "" {
			continue
		}
		out[oid] = ObjectInfo{}
		want = append(want, oid)
		in.WriteString(oid + "\n")
	}
	if len(want) == 0 {
		return out, nil
	}
	raw, err := git.Exec(git.Opts{Dir: mainRoot, Stdin: strings.NewReader(in.String())}, "cat-file", "--batch")
	if err != nil {
		return nil, fmt.Errorf("could not read objects: %s", git.Reason(err))
	}
	rd := bufio.NewReader(bytes.NewReader(raw))
	for range want {
		header, err := rd.ReadString('\n')
		if err != nil {
			return nil, errors.New("could not read objects: cat-file stopped early")
		}
		f := strings.Fields(header)
		if len(f) == 2 && f[1] == "missing" {
			continue
		}
		if len(f) != 3 {
			return nil, fmt.Errorf("could not read objects: cat-file said %q", strings.TrimSpace(header))
		}
		size, err := strconv.Atoi(f[2])
		if err != nil {
			return nil, fmt.Errorf("could not read objects: cat-file said %q", strings.TrimSpace(header))
		}
		body := make([]byte, size+1)
		if _, err := io.ReadFull(rd, body); err != nil {
			return nil, errors.New("could not read objects: cat-file stopped early")
		}
		out[f[0]] = parseObject(f[1], body[:size])
	}
	return out, nil
}

// parseObject reads the headers of a commit or a tag, and the subject.
func parseObject(typ string, body []byte) ObjectInfo {
	info := ObjectInfo{Type: typ}
	if typ != "commit" && typ != "tag" {
		return info
	}
	head, msg, _ := strings.Cut(string(body), "\n\n")
	for _, line := range strings.Split(head, "\n") {
		key, rest, _ := strings.Cut(line, " ")
		switch {
		case key == "object" && typ == "tag":
			info.Target = rest
		case (key == "committer" && typ == "commit") || (key == "tagger" && typ == "tag"):
			info.Time = identTime(rest)
		}
	}
	for _, line := range strings.Split(msg, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			info.Subject = line
			break
		}
	}
	return info
}

// identTime is the time in an identity line: "Name <email> 1759220000 +0200".
func identTime(ident string) int64 {
	i := strings.LastIndex(ident, ">")
	if i < 0 {
		return 0
	}
	f := strings.Fields(ident[i+1:])
	if len(f) == 0 {
		return 0
	}
	t, _ := strconv.ParseInt(f[0], 10, 64)
	return t
}

// PeelCommit follows tags from oid to the commit they end at, reading what
// it has to; "" when they end at something else or at nothing here.
func PeelCommit(mainRoot, oid string, known map[string]ObjectInfo) string {
	for range 10 {
		info, ok := known[oid]
		if !ok {
			more, err := ReadObjects(mainRoot, []string{oid})
			if err != nil {
				return ""
			}
			info = more[oid]
			known[oid] = info
		}
		switch info.Type {
		case "commit":
			return oid
		case "tag":
			oid = info.Target
		default:
			return ""
		}
	}
	return ""
}

// UniqueCommits reads, in one rev-list pass, how many commits each tip has
// that none of keep reaches: 0 for a tip keep contains.
func UniqueCommits(mainRoot string, tips, keep []string) (map[string]int, error) {
	var in strings.Builder
	for _, t := range tips {
		in.WriteString(t + "\n")
	}
	for _, k := range keep {
		in.WriteString("^" + k + "\n")
	}
	raw, err := git.Exec(git.Opts{Dir: mainRoot, Stdin: strings.NewReader(in.String())},
		"rev-list", "--parents", "--stdin")
	if err != nil {
		return nil, fmt.Errorf("could not read what each backup holds: %s", git.Reason(err))
	}
	parents := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		f := strings.Fields(line)
		if len(f) > 0 {
			parents[f[0]] = f[1:]
		}
	}
	out := map[string]int{}
	for _, tip := range tips {
		if _, done := out[tip]; done {
			continue
		}
		seen := map[string]bool{}
		stack := []string{tip}
		for len(stack) > 0 {
			c := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			ps, unique := parents[c]
			if !unique || seen[c] {
				continue
			}
			seen[c] = true
			stack = append(stack, ps...)
		}
		out[tip] = len(seen)
	}
	return out, nil
}

// RefDates reads when each branch was created, from the first entry of its
// reflog.
type RefDates struct {
	mainRoot, logs string
	reftable       bool
}

// NewRefDates finds where the repository at mainRoot keeps its reflogs.
func NewRefDates(mainRoot string) (*RefDates, error) {
	common, err := git.CommonDir(mainRoot)
	if err != nil {
		return nil, fmt.Errorf("could not find the reflogs: %w", err)
	}
	format, err := git.Run(mainRoot, "rev-parse", "--show-ref-format")
	if err != nil {
		return nil, fmt.Errorf("could not find the reflogs: %w", err)
	}
	return &RefDates{mainRoot: mainRoot, logs: filepath.Join(common, "logs"), reftable: format == "reftable"}, nil
}

// Created is the time of the first entry of ref's reflog, and false when ref
// has none.
func (d *RefDates) Created(ref string) (t int64, ok bool, err error) {
	if d.reftable {
		t, ok, err = d.createdInTable(ref)
	} else {
		t, ok, err = d.createdInFile(ref)
	}
	if err != nil {
		return 0, false, fmt.Errorf("could not read from its reflog when %s was created: %w", ref, err)
	}
	return t, ok, nil
}

func (d *RefDates) createdInTable(ref string) (int64, bool, error) {
	lines, err := git.Lines(d.mainRoot, "reflog", "show", "--date=unix", "--format=%gd", ref, "--")
	if err != nil || len(lines) == 0 {
		return 0, false, err
	}
	first := lines[len(lines)-1]
	_, at, _ := strings.Cut(first, "@{")
	t, err := strconv.ParseInt(strings.TrimSuffix(at, "}"), 10, 64)
	return t, err == nil, err
}

func (d *RefDates) createdInFile(ref string) (int64, bool, error) {
	path := filepath.Join(d.logs, filepath.FromSlash(ref))
	// A directory here is left from deleted branches named below this one
	// (a/b under a): ref itself has no reflog.
	if info, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) || err == nil && info.IsDir() {
		return 0, false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	if !lines.Scan() {
		return 0, false, lines.Err()
	}
	entry, _, _ := strings.Cut(lines.Text(), "\t")
	if t := identTime(entry); t > 0 {
		return t, true, nil
	}
	return 0, false, fmt.Errorf("%q has no time", entry)
}

// BeginRun writes a run's meta, the first thing a run does, so a run stopped
// anywhere after is found by its id. Its create is a compare-and-swap: a run
// id taken meanwhile refuses here. wtVersion is the wt that writes it.
func BeginRun(mainRoot, runID string, at time.Time, endpoint *Endpoint, wtVersion string) error {
	gitDir, err := git.CommonDir(mainRoot)
	if err != nil {
		return fmt.Errorf("could not write the run's meta: %s", git.Reason(err))
	}
	return WriteMeta(mainRoot, RunMeta{RunID: runID, Repo: gitDir, SweptAt: at.Unix(), Endpoint: endpoint,
		WtVersion: wtVersion})
}

// MoveBranch pins branch name in run runID, its config section beside the
// pin, and deletes it, in one transaction and only at tip; the rest, and
// afterRef, are repo.RetireBranch's.
func MoveBranch(r *repo.Repo, runID, name, tip, message string, afterRef func(name string) error) error {
	return r.RetireBranch(name, func(section []repo.ConfigEntry) error {
		lines := []string{"create " + PinOf(runID, RefBranch, name) + " " + tip, "delete refs/heads/" + name + " " + tip}
		if len(section) > 0 {
			config, err := pinConfig(r.MainRoot, runID, name, section)
			if err != nil {
				return err
			}
			lines = append(lines, config)
		}
		return UpdateRefs(r.MainRoot, message, lines...)
	}, afterRef)
}

// BranchPins is the run wt sweep or wt remove moves the branches it deletes
// into, so wt refs restore brings them back. The run is begun, its meta
// written, when the first branch goes: a command that deletes nothing mints
// none.
type BranchPins struct {
	// Command is the reflog message the moves are made with.
	Command string
	// WtVersion is the wt that writes the run's meta.
	WtVersion string
	// Begun, when set, is told the run id before its meta is written, so a
	// journal names the run even when a signal comes next.
	Begun func(runID string)
	// AfterRef is MoveBranch's afterRef for every branch moved; nil but in
	// tests.
	AfterRef func(name string) error
	RunID    string
	err      error
}

// Move pins branch name and deletes it, at tip, and returns its pin.
func (b *BranchPins) Move(r *repo.Repo, name, tip string) (string, error) {
	if b.err != nil {
		return "", b.err
	}
	if b.RunID == "" {
		if err := b.begin(r.MainRoot); err != nil {
			b.err = err
			return "", err
		}
	}
	return PinOf(b.RunID, RefBranch, name), MoveBranch(r, b.RunID, name, tip, b.Command, b.AfterRef)
}

// begin mints the run and writes its meta. An id another run holds is
// passed over, and the run is the command's only once its meta is written,
// so finish never drops a meta it did not write.
func (b *BranchPins) begin(mainRoot string) error {
	for range 3 {
		id := NewRunID(time.Now())
		if taken, err := RunTaken(mainRoot, id); err != nil {
			return err
		} else if taken {
			continue
		}
		if b.Begun != nil {
			b.Begun(id)
		}
		if err := BeginRun(mainRoot, id, time.Now(), nil, b.WtVersion); err != nil {
			if b.Begun != nil {
				b.Begun("")
			}
			return err
		}
		b.RunID = id
		return nil
	}
	return errors.New("could not mint a run id no other run holds")
}

// Finish drops the run's meta when the run holds no pin, and returns the run
// left behind: "" when none was begun or none is left.
func (b *BranchPins) Finish(r *repo.Repo, w io.Writer) string {
	if b == nil || b.RunID == "" {
		return ""
	}
	DropEmptyRun(r.MainRoot, b.RunID, w)
	if taken, err := RunTaken(r.MainRoot, b.RunID); err == nil && !taken {
		return ""
	}
	return b.RunID
}

// PinHolding is where run keeps branch name at tip, "" when it does not.
func PinHolding(mainRoot, runID, name, tip string) string {
	if runID == "" || name == "" || tip == "" {
		return ""
	}
	pin := PinOf(runID, RefBranch, name)
	if v, ok, err := git.Resolve(mainRoot, pin); err != nil || !ok || v != tip {
		return ""
	}
	return pin
}

// RestoreFromRun is the argv that puts branch name back from run.
func RestoreFromRun(runID, name string) []string {
	return []string{"wt", "refs", "restore", runID, "--only", refOf(RefBranch, name), "--yes"}
}
