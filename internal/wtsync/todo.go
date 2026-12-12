package wtsync

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strings"
)

// todoPlan is what the run does to the sequencer's list. Commits are named by
// their full ids. "The open group" is one whose pick ran before the list
// starts, as in a resume's list: the list's first fixups and squashes are its.
type todoPlan struct {
	liftPlan
	// checks is the commits that call for a check, picks or folds. The group
	// of each gets a break after it; with tips, the end of its layer gets one
	// instead.
	checks []string
	stack  stackMarks
	// stops puts a break at the end of every layer, where the per-layer steps
	// run, and, with tail, at the end of the list.
	stops, tail bool
	// open says the list starts inside the open group, due that the group is
	// to be checked, and folded that it already took a fixup or squash.
	open, due, folded bool
	// tips moves the breaks of checks to the ends of their layers; carry says
	// the layer the list starts in has already run such a pick.
	tips, carry bool
	// targets, with tips, also puts a break after each group a fixup or squash
	// folds into, when the group calls for a check.
	targets bool
	// edit is the commit an edit run stops at for a person, "" once it went
	// on from there; final ends the list in the break where the run checks the
	// line's content.
	edit  string
	final bool
	// moves is the move! commits to fold: the pick of each is taken out, and
	// its part and then the commit itself go in as the last fixups of its
	// target's group. Only a run's first list has them.
	moves []PartMove
	// sources is the commits that, with targets, get a break after their group
	// although no fixup folds into them (see checkCalls.sources).
	sources []string
	// order is the picks of a reorder in their new order, and markers the
	// order! commits, whose picks are taken out. Only a run's first list has
	// them.
	order, markers []string
	// folds is the order of the folds that git's list must have, or the editor
	// refuses it; nil takes any.
	folds *foldList
	// foldEnd is the commit listed as one more fixup after a group of two or
	// more folds (see foldEnd), and openFolds how many folds of the open group
	// have run.
	foldEnd   string
	openFolds int
}

// stackMarks is where a run rebasing a stack held on one line puts each
// layer's marker: an update-ref line for prefix plus the layer's number,
// after the last line of the layers up to it. layerOf numbers every commit
// of the line by its layer, 1 the bottom, top+1 the line's own commits
// above every layer. The zero value marks nothing.
type stackMarks struct {
	prefix  string
	top     int
	layerOf map[string]int
	// copy is where the editor leaves a copy of the list it wrote, for the
	// run to read the plan from; empty leaves none.
	copy string
	// forkPrefix and forksBelow put a marker for each fork commit of the
	// line's side branches, forkPrefix plus its number, before the first
	// pick above it (after that pick's layer markers), or at the end of the
	// list before its last stops: forksBelow numbers every commit of the
	// line by how many forks lie below it, and forks is how many there are.
	forkPrefix string
	forksBelow map[string]int
	forks      int
}

// foldList is what git's list of an autosquash run is held to: after is, for
// each fold the run replays, the commit it must be listed right after, and
// skip the commits the run does not replay, whose lines say nothing.
type foldList struct {
	after map[string]string
	skip  map[string]bool
}

// foldsRefused is the file the sequence editor at script leaves when git's
// list folds otherwise than expected: the fold, the commit it was expected
// right after and the one it is listed after, "-" for none.
func foldsRefused(script string) string { return script + ".refused" }

func (p todoPlan) edits() bool {
	return len(p.order) > 0 || p.folds != nil || p.liftPlan.edits() || len(p.checks) > 0 || p.stack.top > 0 || p.stops || p.edit != "" || p.final || len(p.moves) > 0 || len(p.sources) > 0 || p.foldEnd != ""
}

// todoEditor writes the script a run hands git as its sequence editor, which
// changes the list as p says and leaves every other line as git wrote it.
//
// A pick to lift gets a break before it and becomes an edit: at the edit stop
// HEAD has moved past the break only if git committed the pick, and did not
// drop it as already upstream. The list abbreviates ids, so a pick is matched
// by its id being a prefix of the full one. POSIX sh only: git runs the script
// through the shell wherever the run is.
func todoEditor(w io.Writer, p todoPlan) {
	var layers []string
	for sha, n := range p.stack.layerOf {
		layers = append(layers, fmt.Sprintf("%s=%d", sha, n))
	}
	sort.Strings(layers)
	var below []string
	for sha, n := range p.stack.forksBelow {
		if n > 0 {
			below = append(below, fmt.Sprintf("%s=%d", sha, n))
		}
	}
	sort.Strings(below)
	var parts, moved []string
	for _, m := range p.moves {
		parts = append(parts, m.Target+"="+m.Part+":"+m.Commit)
		moved = append(moved, m.Commit)
	}
	fmt.Fprintln(w, "#!/bin/sh")
	fmt.Fprintln(w, "# wt sync: stop before and after the picks that may need a version lift,")
	fmt.Fprintln(w, "# leave out the picks trunk already carries, stop after the picks to check,")
	fmt.Fprintln(w, "# and mark where each layer of a stack ends")
	if p.folds != nil {
		verifyFolds(w, *p.folds)
	}
	if len(p.order) > 0 {
		reorderPicks(w, p.order, p.markers)
	}
	fmt.Fprintf(w, "marks='%s'\n", strings.Join(p.marks, " "))
	fmt.Fprintf(w, "drops='%s'\n", strings.Join(p.drops, " "))
	fmt.Fprintf(w, "checks='%s'\n", strings.Join(p.checks, " "))
	fmt.Fprintf(w, "layers='%s'\n", strings.Join(layers, " "))
	fmt.Fprintf(w, "top=%d\n", p.stack.top)
	fmt.Fprintf(w, "mapref=%s\n", shellQuote(p.stack.prefix))
	fmt.Fprintf(w, "forkat='%s'\n", strings.Join(below, " "))
	fmt.Fprintf(w, "forks=%d\n", p.stack.forks)
	fmt.Fprintf(w, "forkref=%s\n", shellQuote(p.stack.forkPrefix))
	fmt.Fprintf(w, "copy=%s\n", shellQuote(p.stack.copy))
	fmt.Fprintf(w, "parts='%s'\n", strings.Join(parts, " "))
	fmt.Fprintf(w, "moved='%s'\n", strings.Join(moved, " "))
	fmt.Fprintf(w, "sources='%s'\n", strings.Join(p.sources, " "))
	fmt.Fprintf(w, "stops=%s\n", map[bool]string{true: "1"}[p.stops])
	fmt.Fprintf(w, "tail=%s\n", map[bool]string{true: "1"}[p.stops && p.tail])
	fmt.Fprintf(w, "edit=%s\n", shellQuote(p.edit))
	fmt.Fprintf(w, "final=%s\n", map[bool]string{true: "1"}[p.final])
	fmt.Fprintf(w, "tips=%s\n", map[bool]string{true: "1"}[p.tips])
	fmt.Fprintf(w, "targets=%s\n", map[bool]string{true: "1"}[p.tips && p.targets])
	fmt.Fprintf(w, "due=%s\n", map[bool]string{true: "1"}[p.tips && p.carry])
	grouped := p.open && p.due
	fmt.Fprintf(w, "foldend=%s; folds=%d\n", shellQuote(p.foldEnd), p.openFolds)
	fmt.Fprintf(w, "pend=%s; gc=%s; open=%s; marked=0; forked=0; brk=; mv=\n", map[bool]string{true: "1"}[grouped && (!p.targets || p.folded)], map[bool]string{true: "1"}[p.targets && grouped], map[bool]string{true: "1"}[p.open])
	fmt.Fprintf(w, "%s\n", `close_group() { if [ -n "$pend" ]; then if [ -n "$1" ] && [ -n "$tips" ] && [ -n "$due" ]; then pend=; else printf 'break\n'; pend=; brk=1; fi; fi; }`)
	fmt.Fprintf(w, "%s\n", `tipbreak() { if [ -n "$tips" ] && [ -n "$due" ]; then printf 'break\n'; due=; brk=1; fi; }`)
	fmt.Fprintf(w, "%s\n", `stop() { [ -z "$stops" ] || [ -n "$brk" ] || printf 'break\n'; brk=; }`)
	fmt.Fprintf(w, "%s\n", `flush() { while [ "$marked" -lt "$1" ]; do marked=$((marked+1)); tipbreak; stop; printf 'update-ref %s%s\n' "$mapref" "$marked"; done; }`)
	fmt.Fprintf(w, "%s\n", `fold_line() { fid=${1#* }; case "$fid" in -[Cc]\ *) fid=${fid#* } ;; esac; fid=${fid%% *}; for fm in $checks; do case "$fm" in "$fid"*) if [ -n "$open" ]; then if [ -n "$tips" ]; then due=1; [ -z "$targets" ] || gc=1; else pend=1; fi; fi; break ;; esac; done; [ -z "$targets" ] || [ -z "$gc" ] || [ -z "$open" ] || pend=1; printf '%s\n' "$1"; folds=$((folds+1)); brk=; }`)
	fmt.Fprintf(w, "%s\n", `end_moves() { for x in $mv; do fold_line "fixup ${x%%:*}"; fold_line "fixup ${x#*:}"; done; mv=; }`)
	fmt.Fprintf(w, "%s\n", `end_group() { end_moves; if [ -n "$foldend" ] && [ "$folds" -ge 2 ]; then printf 'fixup %s # `+foldEndSubject+`\n' "$foldend"; fi; folds=0; }`)
	fmt.Fprintf(w, "%s\n", `fflush() { while [ "$forked" -lt "$1" ]; do forked=$((forked+1)); printf 'update-ref %s%s\n' "$forkref" "$forked"; brk=; done; }`)
	fmt.Fprintln(w, `{`)
	fmt.Fprintln(w, `while IFS= read -r line || [ -n "$line" ]; do`)
	fmt.Fprintln(w, `  case "$line" in`)
	fmt.Fprintln(w, `    "pick "*|"edit "*)`)
	fmt.Fprintln(w, `      rest=${line#* }; id=${rest%% *}; out=$line; check=; pre=`)
	fmt.Fprintln(w, `      for m in $marks; do case "$m" in "$id"*) pre=1; out="edit $rest"; break ;; esac; done`)
	fmt.Fprintln(w, `      case "$edit" in "$id"*) out="edit $rest" ;; esac`)
	fmt.Fprintln(w, `      gone=; for m in $drops; do case "$m" in "$id"*) out=""; gone=1; break ;; esac; done`)
	fmt.Fprintln(w, `      for m in $moved; do case "$m" in "$id"*) out=""; break ;; esac; done`)
	fmt.Fprintln(w, `      for m in $checks; do case "$m" in "$id"*) check=1; break ;; esac; done`)
	fmt.Fprintln(w, `      if [ -n "$out" ]; then`)
	fmt.Fprintln(w, `        end_group`)
	fmt.Fprintln(w, `        layer=$((top+1))`)
	fmt.Fprintln(w, `        for l in $layers; do case "${l%%=*}" in "$id"*) layer=${l#*=}; break ;; esac; done`)
	fmt.Fprintln(w, `        fb=0; for l in $forkat; do case "${l%%=*}" in "$id"*) fb=${l#*=}; break ;; esac; done`)
	fmt.Fprintln(w, `        le=; [ "$marked" -ge $((layer-1)) ] || le=1; close_group "$le"; flush $((layer-1)); fflush "$fb"`)
	fmt.Fprintf(w, "%s\n", `        [ -z "$pre" ] || printf 'break\n'`)
	fmt.Fprintln(w, `        [ -z "$tips" ] || { [ -z "$check" ] || due=1; gc=$check; check=; }`)
	fmt.Fprintf(w, "%s\n", `        printf '%s\n' "$out"; pend=$check; open=1; brk=`)
	fmt.Fprintln(w, `        for m in $parts; do case "${m%%=*}" in "$id"*) mv="$mv ${m#*=}" ;; esac; done`)
	fmt.Fprintln(w, `        [ -z "$targets" ] || for m in $sources; do case "$m" in "$id"*) due=1; gc=1; pend=1; break ;; esac; done`)
	fmt.Fprintln(w, `      fi ;;`)
	fmt.Fprintln(w, `    "fixup "*|"squash "*)`)
	fmt.Fprintf(w, "%s\n", `      case "$line" in *" `+foldEndSubject+`") ;; *) [ -n "$gone" ] || fold_line "$line" ;; esac ;;`)
	fmt.Fprintf(w, "%s\n", `    "update-ref `+ForkMapPrefix+`"*) end_group; close_group; printf '%s\n' "$line"; brk= ;;`)
	fmt.Fprintf(w, "%s\n", `    "update-ref "*) end_group; close_group 1; tipbreak; stop; printf '%s\n' "$line" ;;`)
	fmt.Fprintf(w, "%s\n", `    "break"|"break "*) end_group; close_group; printf '%s\n' "$line"; brk=1 ;;`)
	fmt.Fprintf(w, "%s\n", `    ""|"#"*) end_group; printf '%s\n' "$line" ;;`)
	fmt.Fprintf(w, "%s\n", `    *) end_group; printf '%s\n' "$line"; brk= ;;`)
	fmt.Fprintln(w, `  esac`)
	fmt.Fprintln(w, `done < "$1"`)
	fmt.Fprintln(w, `end_group; close_group 1; flush "$top"; fflush "$forks"; tipbreak`)
	fmt.Fprintln(w, `if { [ -n "$tail" ] || [ -n "$final" ]; } && [ -z "$brk" ]; then printf 'break\n'; fi`)
	fmt.Fprintln(w, `} > "$1.wt" && mv "$1.wt" "$1" && { [ -z "$copy" ] || cp "$1" "$copy"; } &&`)
	fmt.Fprintf(w, "%s\n", `{ [ -z "$edit" ] || printf '%s\n' "$edit" > "$(dirname "$1")/wt-sync-edit"; }`)
}

// reorderPicks writes the part of the editor that puts git's own pick lines
// in order and takes out those of markers, before anything else reads the
// list. A list without one of order, or with a pick of neither, is refused.
// It is for a line with no fixup! or squash! commit.
func reorderPicks(w io.Writer, order, markers []string) {
	fmt.Fprintf(w, "order='%s'\n", strings.Join(order, " "))
	fmt.Fprintf(w, "ordered='%s'\n", strings.Join(append(slices.Clone(order), markers...), " "))
	fmt.Fprintf(w, "%s\n", `(`)
	fmt.Fprintf(w, "%s\n", `for o in $order; do found=; while IFS= read -r line || [ -n "$line" ]; do case "$line" in "pick "*|"edit "*) id=${line#* }; id=${id%% *}; case "$o" in "$id"*) printf '%s\n' "$line"; found=1 ;; esac ;; esac; done < "$1"; [ -n "$found" ] || exit 1; done`)
	fmt.Fprintf(w, "%s\n", `while IFS= read -r line || [ -n "$line" ]; do case "$line" in "pick "*|"edit "*) id=${line#* }; id=${id%% *}; found=; for o in $ordered; do case "$o" in "$id"*) found=1 ;; esac; done; [ -n "$found" ] || exit 1 ;; *) printf '%s\n' "$line" ;; esac; done < "$1"`)
	fmt.Fprintf(w, "%s\n", `) > "$1.order" && mv "$1.order" "$1" || { printf 'order\n' > "$0.refused"; exit 1; }`)
}

// verifyFolds writes the part of the editor that reads git's list before it
// changes it, and fails, so that git replays nothing, when a fold is not
// listed right after the commit list has for it, or is listed as a pick.
func verifyFolds(w io.Writer, list foldList) {
	var expect []string
	for fold, after := range list.after {
		expect = append(expect, fold+"="+after)
	}
	slices.Sort(expect)
	fmt.Fprintf(w, "expect='%s'\n", strings.Join(expect, " "))
	fmt.Fprintf(w, "skip=' %s'\n", strings.Join(slices.Sorted(maps.Keys(list.skip)), " "))
	fmt.Fprintf(w, "%s\n", `want_of() { want=-; for e in $expect; do case "$e" in "$1"*) want=${e#*=}; return 0 ;; esac; done; return 1; }`)
	fmt.Fprintf(w, "%s\n", `refuse() { printf '%s %s %s\n' "$1" "$2" "$3" > "$0.refused"; exit 1; }`)
	fmt.Fprintf(w, "%s\n", `prev=-`)
	fmt.Fprintf(w, "%s\n", `while IFS= read -r line || [ -n "$line" ]; do`)
	fmt.Fprintf(w, "%s\n", `  case "$line" in "pick "*|"edit "*|"fixup "*|"squash "*) ;; *) continue ;; esac`)
	fmt.Fprintf(w, "%s\n", `  id=${line#* }; case "$id" in -[Cc]\ *) id=${id#* } ;; esac; id=${id%% *}`)
	fmt.Fprintf(w, "%s\n", `  case "$skip" in *" $id"*) continue ;; esac`)
	fmt.Fprintf(w, "%s\n", `  case "$line" in`)
	fmt.Fprintf(w, "%s\n", `    "pick "*|"edit "*) ! want_of "$id" || refuse "$id" "$want" - ;;`)
	fmt.Fprintf(w, "%s\n", `    *) want_of "$id" || refuse "$id" - "$prev"; case "$want" in "$prev"*) ;; *) refuse "$id" "$want" "$prev" ;; esac ;;`)
	fmt.Fprintf(w, "%s\n", `  esac`)
	fmt.Fprintf(w, "%s\n", `  prev=$id`)
	fmt.Fprintf(w, "%s\n", `done < "$1"`)
}

// sequenceEditor is todoEditor for a list with nothing to check.
func sequenceEditor(w io.Writer, marks, drops []string) {
	todoEditor(w, todoPlan{liftPlan: liftPlan{marks: marks, drops: drops}})
}
