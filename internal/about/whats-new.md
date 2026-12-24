# What's new

Newest first, each heading stamped with the local date and time of the change
(several land per day). `wt about` prints the newest 5 entries, so keep each entry to a few lines a human
would want read out to them; the full story is in git history.

## 2026-12-24 23:31 — wt remove no longer renames a branch

A branch that is kept keeps its name, always. `wt remove` took an unmerged branch wt had made, and nothing else used, out of
its `<type>_wt/` prefix (`fix_wt/login` became `login`); now it leaves every unmerged branch as it is. `wt restore` still gives
back the name of a branch an older wt renamed. In `--json`, `keepAs` is always null and `staleRoutes` always empty.

## 2026-12-24 23:00 — Setup reads worktree.conf as bash does, and copies only into the worktree

A list in `worktree.conf` whose `)` stood at the end of its last item's line swallowed the settings after it, so a new worktree
could go without its `.env`. Such a file now means what it says, as do quoted blanks, a `#` inside a word and backslashes. A quote
or a list left open, or a second setting on one line, is an error that names the line. And where a branch has made a folder a
symlink out of the worktree, setup no longer copies developer files through it: it names the entry it could not copy.

## 2026-12-24 22:53 — wt prints no token, and nothing that steers your terminal

With a token in a remote's address, a push that failed without a word or ran out of time printed it, and so did a refusal
because the address had changed. `wt remove` and `wt sweep` showed it in the command line of a git still running in the
worktree. wt now leaves the credentials out of every address it prints, in text and `--json`, and says so when only they
differ. An escape sequence in a commit's subject, a file's name, a pull request's title or a lock's reason is printed as
plain text. Files and logs already on disk are as they were: "A token in a remote's address" in `docs/configuration.md` says
how to find and clear a token there.

## 2026-12-24 22:23 — wt judges the right worktree when git runs it

Run from a git alias, a hook or `git rebase --exec` in a linked worktree, wt took what git told it about that worktree for
every other one: `wt remove other` could find `other` merged because the worktree you stood in was, and delete its folder.
It now goes by the folder you are in and the worktree you name, as in a plain shell. So do `wt exec`, `wt attach` and
`wt_rm_me` in the shell. A `GIT_DIR` of your own counts only for a bare repository, from a folder that is in none.

## 2026-12-24 20:49 — wt checkout puts a branch in the folder of its own type

`wt checkout fix_wt/login` made its worktree in `feat_wt/login`, the default type's folder, and `wt list` then marked it as
a layout it did not know. It now goes in `fix_wt/login`, where `wt new` would have put it. Worktrees made the old way stay
where they are and work as before; `wt list` and `wt doctor` take any `<type>_wt/<name>` folder as wt's own.

## 2026-12-24 19:43 — wt sync doctor goes on when a worktree's folder is gone

A worktree whose folder was deleted by hand stopped `wt sync doctor` with an error that read as if git were missing. It
and `wt doctor` now name the worktree, with `git worktree prune`, and first what would go with it: a commit on no
branch, what was staged there, or a submodule's repository.

## 2026-12-24 19:42 — wt checkout says what is in a folder that is taken

`wt checkout` into a folder that is taken names the branch there and a command with a work name that is free.

## 2026-12-24 19:41 — wt remove keeps the name of a branch something else uses

An unmerged branch wt made was always renamed out of its `<type>_wt/` prefix when its worktree went, also when it was
pushed or part of a stack. It now keeps its name when it has an upstream, a push, a wt sync record, a place in a
`gh stack` or an open pull request, as far as the repository can tell without asking GitHub. The plan says which, or why
the branch is renamed. Such a branch also keeps where it pushes when its remote branch has moved on, and the plan says so.

## 2026-12-24 14:33 — wt sync undo works when a branch of the run is gone

A run could not be undone, resumed or started again once one of its branches had been deleted. `wt sync undo` now puts
back the others, leaves that branch deleted and names the `git branch` command that brings it back. An undo that stops
part way names the command that finishes it, also with `--force`. Where a branch has a later run undo still refuses, and
now says how to finish the earlier run or give it up by hand. A run left by a wt from before v0.21.0 has to be undone
with wt v0.26.0, which stops at a deleted branch: the message now names the `git branch` command to run first.

## 2026-12-24 09:47 — wt doctor no longer names an undo that would take back a later run

For a stack record from before v0.21.0, `wt doctor` and `wt sync doctor` always said `wt sync undo <branch>`, which
takes back the branch's latest run: newer work, if the branch was rebased since. They now name undo only where it
takes back the record's own run, and otherwise say that the record is left over and which file to delete.

## 2026-12-24 09:21 — a wt sync record from before v0.21.0 is refused by name

`wt sync` no longer reads what a wt from before v0.21.0 left behind: a stopped run, a stack's record, owed steps or a
kept push. The command that meets one changes nothing and names the file, wt v0.26.0, the last one that reads it, and
the command that finishes or drops it there. `wt doctor` and `wt sync doctor` list them all, with the `rm` for one no
command reaches.

## 2026-12-24 06:09 — the keeper remembers what it has not pushed

A `wt sync keep` pass that ended early, at a fetch that failed for one, forgot the branches earlier passes had left
unpushed, and one killed during its pushes had written none of them down. They now stay on record as long as the branch
is where the pass left it: `wt sync keep status` names them, and the next pass pushes them, or with `--no-push` prints
the command. A pass that cannot write them down pushes nothing.

## 2026-12-24 05:57 — a commit you make while a wt sync step runs stays yours

`wt sync` took whatever was on the branch after its steps for its own work: a commit you made meanwhile was pushed, and
undo dropped it. It now names that commit, stops the steps and pushes nothing, and a plain `wt sync undo` refuses. A tracked
file staged while a step runs is not committed either. The line of each step names the files wt committed.
A step that runs `git commit` itself, or `git add` on a tracked file, is now left owed, and so is one whose commit a
hook amends: declare `commit:` in `.wt-sync.yaml`, let wt commit, and add new files with `git add -N`.

## 2026-12-24 04:34 — wt sync resume finishes a stack run killed after its rebase

A `--stack` run killed after its rebase left its layers behind, and only undo took it back. `wt sync resume <work>` now
settles the layers, and `wt sync steps <work> --stack` runs the steps it had left. `wt sync undo <work>` still puts back
the line and every layer. Both refuse while the run's process is still there. The overview, `wt list` and `wt sync doctor`
name a run that waits for this. A check a stack run could not run is now owed like a step, and `wt sync steps` runs it.

## 2026-12-24 00:27 — a wt sync run killed during its steps can be finished or undone

A run killed after its rebase left nothing that said which steps it still had to run, and a plain `wt sync undo` took
its commits for yours. A run now writes its steps down before the first one: `wt sync steps <work>` runs what is left,
and `wt sync undo <work>` puts the branch back, owing what it owed before that run. A run killed before it had moved
every branch it moves has to be undone before the next. If the steps cannot be written down, none runs and no layer
moves. The branches below that are in no worktree now move before the steps run.
`wt sync doctor` has a new row, `stopped`, for a worktree whose run was killed before it wrote anything.

## 2026-12-24 00:01 — wt sync undo no longer overwrites a file git does not track

`wt sync undo` replaced an untracked or ignored file, or a folder of them, where the branch's old tip has a file
of its own. It now changes nothing in any worktree and names the files: move them away and run it again. A failed
`wt sync` that puts its own rebase back asks the same first, and leaves the rebase for `wt sync undo` if one is there.

## 2026-12-23 23:32 — a tag or branch named like another is no longer taken for it

A tag or a local branch named `origin/main`, or a tag with a branch's name, could be read in place of trunk or of
that branch: by `wt sync`, `wt up`, `wt status`, the keeper, `wt new --base` and a new T3 Code thread. wt now asks
git for the ref itself. `wt new --base` takes a branch before a tag of the same name, `~1` and the like included, and
refuses a name that starts with `-`.

## 2026-12-23 23:03 — .wt-sync.yaml: a second document is refused, and a mistyped key is named

A `.wt-sync.yaml` with a `---` and a second document after the first was read without a word about the second.
It is now refused: merge the two. A key wt does not know is named with its line and the keys that can stand there.
The file is read more strictly: a comment needs a space before its `#`, and an item ending in a colon needs quotes.

## 2026-12-21 08:33 — wt no longer hangs on a git that has already exited

On macOS, `wt sync rebase` and the `wt sync` look could hang for good partway through, waiting on a git
that had already finished, most often while working out a stack. wt now also asks every 100 ms whether
the git has exited, so a missed exit costs at most that.

## 2026-12-16 08:25 — wt doctor names sync records an older wt wrote

Records of `wt sync` written before v0.21.0 are read through v0.26.0 and refused by the release after it.
`wt doctor`, in every repository, and `wt sync doctor`'s new `old-records` row name each one still there, which
run it is, and what finishes or drops that run: a resume or undo, `wt sync steps`, `wt sync push --stack` or its
`--forget`, or, where no worktree has the branch any more, the file to delete. For a handover that did not record
HEAD, the plan row and the overview now offer `wt sync undo --force`, not the plain undo that refuses it.

## 2026-12-16 08:14 — wt list says when each worktree last changed

`wt list` has a CHANGED column: how long ago each worktree's last commit was written (`3h`, `2d`, `6w`), by
author date, so a `wt sync` rebase does not count. A `*` after it marks uncommitted work, as `wt status` counts
it. `wt list --sort changed` puts the worktree you worked on last first, under the main checkout, and
`wt list --json` carries both as `authoredAt` and `checkout`.

## 2026-12-16 07:32 — `wt list --json` for tools

`wt list --json` prints every worktree of the repository as one object: its name, type, branch, commit and
subject, path, whose layout it is in (wt's own, T3 Code's, Superset's, Orca's or none), and its pull request
with what the checks say, from the cache `wt list` already keeps. `wt schema list` prints its schema.

## 2026-12-15 19:41 — wt works beside Orca's worktrees

`wt list` marks the worktrees Orca makes `o`, wherever Orca's settings put them; `wt doctor` passes them and
`wt setup` provisions them in place. Orca deletes them and their branches itself, so `wt sweep` leaves them to it,
and `wt remove` and `wt migrate` warn first. Put `wt setup --source orca` in Orca's local setup hook to provision
each new one; `wt doctor` says whether Orca runs it. Any worktree in Superset's tree now counts as Superset's,
so `wt doctor` passes one whose branch was renamed instead of asking to migrate it.

## 2026-12-14 10:08 — T3 Code can make its worktrees through wt

`wt t3 enable` in a repository has T3 Code run wt for a new thread's worktree: its branch is cut from a freshly
fetched trunk, as `wt new` cuts one, and a folder that went missing comes back provisioned. T3 still picks the
path and the name. Approve the command in T3 once per project and machine; until you do, T3 makes no worktree
there. `wt t3 disable` undoes it, and `wt doctor` says which it is.

## 2026-12-12 14:38 — wt sync keeps a commit made while the rebase starts

When git refused to start a rebase, `wt sync` put the branch back where it had found it, and took a commit made
in the meantime, by you or by your pre-rebase hook, out of it. Now it leaves a branch that moved alone, says so,
and rebases nothing: run it again.

## 2026-12-12 13:50 — The list of a stopped rebase names each commit by its subject

With `rebase.instructionFormat` set, the list that `git rebase --edit-todo` shows you at a stop `wt sync` left to
you was worded your way. It now has each commit's subject, as git writes it by default.

## 2026-12-12 12:42 — wt sync doctor names a broken trunk ref

When the ref of trunk on origin was broken, `wt sync doctor` told you to fetch, which does not mend it. It now
names the ref.

## 2026-12-12 12:41 — wt sync undo names a broken ref of the run

When the ref that says where a run left a branch was broken, `wt sync undo` said the branch had moved. It now
names that ref and refuses, unless the branch is still where the run found it. `--force` goes past it and keeps
what the branch has now under a safety ref. Past a broken ref of a fast-forward it still ends with an error, as
wt cannot tell which commit to take out of the branch's reflog.

## 2026-12-12 12:40 — wt names a broken local trunk

In a repository with no configuration whose local trunk ref is broken, and whose trunk was not fetched, wt said
that trunk is not fetched and suggested `wt init`. It now names the broken ref.

## 2026-12-12 12:37 — wt knows it is outside a repository in any language

With git set to another language than English, wt took "no repository here" for a git that failed, so
`wt doctor` outside a repository stopped instead of checking the repositories you listed. The language of what
git prints to you, and of your hooks, stays as it is.

## 2026-12-12 12:36 — wt refs sweep stops at a reflog it cannot read

A backup is as old as its branch, which wt reads from the reflog. When that could not be read, wt used the date
of the last commit, so a branch made today from an old commit could be swept as an old backup. The plan now
stops and names the branch. A branch that has no reflog still goes by its last commit.

## 2026-12-12 12:34 — wt refs restore leaves a name whose ref is broken

The plan of `wt refs restore` took a name whose ref is broken for a free one, and the run then failed on it and
exited 1. The plan now says the ref is broken, and the run leaves that row as it leaves a name that is taken: it
puts the others back and exits 0. `--json` has it as the action `broken`.

## 2026-12-12 12:30 — A rebase that never started no longer asks for recovery

When a worktree was switched to a branch at another commit just before its rebase, wt rebased nothing, but
`--json` said `needsRecovery` and named a `wt sync undo` that had nothing to undo. The row now says `restored`,
with no recovery.

## 2026-12-12 12:30 — wt purge reads a broken pin in any language

A pin git cannot read refuses `wt purge`. With git set to another language than English, wt took such a pin for
one already gone, and went on. It is now refused in any language, and so is a purge when git cannot say where
the git dir is.

## 2026-12-12 12:27 — wt sweep --move-to stops when the git dir cannot be read

The folder `--move-to` names may not lie inside the git dir. When git could not say where that is, the check was
skipped. Now nothing is moved or deleted, and wt says what git said.

## 2026-12-12 10:30 — wt sync steps --all says why it does not use the recorded base

When the run that left the steps owed could not read the branch it left, no range is recorded.
`wt sync steps` refused that and said so, but with `--all` it went on from another base without a reason.
It now gives the same reason there.

## 2026-12-12 10:19 — Ctrl-C stops the whole run

After Ctrl-C, wt could still go on for a moment: move a worktree's directories, write a record, copy a file
into a new worktree or take a lock, after it had said what was done. Now it makes no new change once the
signal is in, so what an interrupted `wt remove`, `wt purge`, `wt restore`, `wt new --json` or sync run
reports is what is on disk. Only a purge's file deletion and a cache clone already under way may go on until
wt exits. A clean-up that is stuck ends by itself after a minute, and a second Ctrl-C ends
`wt sync fixup --by-owner` as it ends the rest.

## 2026-12-12 10:05 — wt refs restore brings a branch's upstream and push destination back

A branch `wt sweep`, `wt remove` or `wt refs sweep` deletes now has its config pinned with it, and
`wt refs restore` puts it back: the upstream, the destination `wt sync push-to` recorded and the rest.
Config set for that branch since the sweep stays as it is, and the plan says so; `--json` has it as `config`
on each item. Branches pinned before this come back as they did, without their config.

## 2026-12-12 10:01 — wt sync --onto stops when git cannot check the target

`--onto` refuses a branch that is a layer of the stack being rebased. When git failed on that question, wt
took it for "not a layer" and went on. It now stops before anything moves, with what git said; so it does for
`--upstream`, and a side branch held because the line's tip could not be checked says that is why.

## 2026-12-12 10:01 — wt says when a deleted branch's config stayed behind

When `wt sweep`, `wt remove` or `wt refs sweep` deletes a branch and git cannot remove its config section
(another git holds the config's lock, say), the branch is reported as partly done, with the command that
clears the section. It used to say nothing, and a new branch of that name took over the old one's upstream
and push destination.

## 2026-12-12 09:58 — A branch git calls broken is no longer taken for one that is not there

When git cannot read what a branch points at, as after a disk filled up, wt took the branch for missing and
went on as if its name were free. `wt new`, `wt checkout` and `wt migrate` now stop and say that the ref
is broken.

## 2026-12-12 09:20 — A GitHub remote whose user name is an email address is read right

With a remote such as `https://me@example.com@github.com/acme/server`, wt took `example.com@github.com` for
the host and asked `gh` about that. It now reads `github.com`, so pull requests show up for such a checkout.

## 2026-12-12 08:26 — wt sync wait follows a run from its start, not from its first lock

A wait started while a run still fetches, or asks its question, now follows that run. One refused before it
took a lock ends the wait with its own message and exit code, where the wait used to see no run and hold on;
`--last` prints such a run too. The run that holds the worktree's lock comes first, and when another one
takes the lock while the wait follows a run, the wait says so and follows that one.

## 2026-12-12 08:12 — wt sync wait follows wt up

`wt up` now keeps a copy of what it prints, as `wt sync rebase` does, so `wt sync wait` shows it as it goes
and exits with its code, and `wt sync wait --last` prints the one that ended.

## 2026-12-11 17:15 — wt sync resume of a plain branch lets its lock go before it asks to push

A resume held the worktree's lock while its push question waited for an answer, so another run or
`wt sync undo` of that worktree was refused for as long as the question stood. It now lets the lock go
before it asks, as `wt sync rebase` does. The question about a `--stack` line's push is still asked under
the lock, by a run and a resume alike.

## 2026-12-11 17:13 — wt sync resume picks up a run cut short at a layer's end

A resume interrupted while a per-layer step committed, or after a layer end and before the next
stop, left the next resume one commit short: it could say the step changed nothing, leave the layer
behind the step's commit, or end "not completed". Each layer end and each step's commit is now
recorded before the run goes on, so the next resume carries on from it. A commit you make or amend
there yourself is left alone: the resume refuses, and says how to keep it and go on.

## 2026-12-11 17:09 — wt restore and wt purge wait for a removal still moving into the folder

`wt remove --move-to` and `wt sweep --move-to` now hold the folder's lock from the moment they make it until
the branch step is recorded, the lock `wt restore` and `wt purge` take. A restore or purge started while a
worktree is still being moved in is refused ("a removal is moving a worktree into …") instead of working from
a half-written `recovery.json`; run it again once the removal is done. `--dry-run` refuses the same way, with
the new problem code `busy` in `--json`.

## 2026-12-11 17:03 — wt migrate holds wt sync's lock while it renames and moves

`wt migrate` takes the worktree's `wt-sync.lock` for the rename of its branch and the move of its checkout,
the two things a `wt sync` run names it by, so no run starts there halfway. A run that tries is told wt
migrate holds it, and a migrate that meets a removal's lock names the removal. Under the lock it plans again,
and refuses a worktree that changed since the plan was printed.

## 2026-12-11 16:58 — wt remove and wt sweep hold wt sync's lock while they remove

A removal now takes the worktree's `wt-sync.lock` before its last check and holds it until the checkout is
gone or quarantined, so no `wt sync` run can start there in between; a run that tries is told a removal holds
it. A removal that meets another removal's lock says so instead of blaming a sync run. Ctrl-C releases the
lock. One a killed removal left is taken over at once by the next command, a `wt sync` run included, and
`wt restore` takes it off a worktree it puts back.

## 2026-12-11 16:47 — wt sync leaves a run's records alone when a newer wt wrote them

The handover, a stack run's record, a line's push record and what a run left owed now say which
format wrote them. A wt that meets a record from a newer wt refuses it by name instead of reading
it in part, and never writes it back in its own older shape: finish that run with the newer wt.

## 2026-12-10 22:20 — wt sync push --stack --unrecorded pushes a line moved outside wt

A stack rewritten by git itself (a rebase by hand, `git branch -f`, a script) has no push record, so
`wt sync push --stack` refused it. `--unrecorded` now pushes it in one atomic push, each branch over a
lease on its remote branch as last fetched, and only where the branch once had that commit. A branch
whose remote holds somebody else's push is named and nothing is pushed. `--dry-run` shows every lease.

## 2026-12-10 21:49 — the fold look says how a run with held layers or side branches ends

A fold whose layers or side branches the run holds folds the line and then ends `not completed: <work> (N
layers held, M side branches held)` with a failing status. The look's run line now says so ("folds the line
in place; ends not completed: 2 layers held"), so a script is not surprised by the status.

## 2026-12-10 21:47 — the look and the run name the same reason when two refuse a fold

A fold with a fixup that names no commit and a step whose docker is down was refused for the fixup by the
look and for docker by the run, and the text and `--json` looks disagreed when a lock was in it too. Now all
three say what the line holds first (a reorder, a fixup, a `move!` commit), then the worktree's state, then
another run's lock, then a need that does not answer. A run refuses a bad fixup or a locked worktree before it
probes anything; in `--json` a run refused for its fixups or `move!` commits now has `error` set and its
worktree `notRun`, where the worktree was `restored` (`sync-run` 2.8.0).

## 2026-12-10 21:29 — the look sees another run's lock on a layer's worktree

A layer or side branch whose worktree another run has locked is held by a run. `wt sync <work> --stack` now
shows it as `locked` and lists it as held; before, the look said it would be re-pointed or carried, and the
run then held it and ended "not completed". In `--json` the state is `locked`.

## 2026-12-10 21:22 — a --json run that could not print its result exits 1

A run with `--json` that succeeded but could not write its result object (stdout closed, a full disk) exited 0
with nothing on stdout. It exits 1 now and says `the result object was not written` on stderr; what the run did
is done.

## 2026-12-10 21:17 — the fold look no longer calls a layer unchanged where an owed step may move it

`wt sync <work> --stack --autosquash` listed a layer below every fixup's target as unchanged even when the
last run left a step owed there. The run runs that step, and one that commits moves the layer and the layers
above it. The look now lists them under "may be re-pointed" (`fold.mayRepoint` in `--json`), also on a line
with no fixup, where it said the fold changes nothing.

## 2026-12-10 21:17 — wt sync keep start checks one repository as --all does

`wt sync keep start` in a repository with no `.wt-sync.yaml` on trunk installed a keeper whose every pass
failed, and beside a job launchd still had loaded with its plist gone it installed a second. Both are refused
now, with the reason `--all` already gave.

## 2026-12-10 21:10 — the keeper retries only the commit its pass left

A keeper pass recorded a branch it left unpushed at whatever `HEAD` was a moment later, so a commit made
just after the rebase could be pushed by the next pass unchecked. It records the commit its run left; a
branch that has moved since is left to whoever moved it.

## 2026-12-10 21:08 — the wt mod refuses a schema it was not written for

The mod read whatever `wt status`, `wt up` and the sync verbs printed without looking at `schema`, so a new
major would have been shown with the old field names. It now says which schema it reads and which wt printed,
and offers no push or undo from a result it cannot read.

## 2026-12-10 21:06 — the wt mod says when wt status fails

When `wt status --json` failed (wt missing, too old, or no answer in 20 seconds) the mod's line vanished and
`/wt refresh` said "No wt worktree here." The line, `/wt refresh` and the dialog now show wt's own error; only
a folder outside any git repository stays quiet.

## 2026-12-10 20:57 — wt status --json sees a handover it cannot read

A worktree whose handover file does not parse was reported as `upEligible` by `wt status --json`, while
`wt up` refused it. The plan now reports it as `handedOver`, as the run treats it.

## 2026-12-10 20:56 — --push-line without --stack is refused

`wt sync rebase <work> --push-line` without `--stack` took the flag and ignored it. It is a usage error
now, like the other flags that only mean something for a stack.

## 2026-12-10 20:54 — a look at the keeper no longer makes a pass skip

`wt sync`, `wt sync keep status` and the doctor take the keeper's lock for an instant to see whether a pass is
running. A pass that started in that instant exited as "already running" with nothing recorded; it now
tries the lock again for a moment before it concludes another pass holds it.

## 2026-12-10 20:54 — the keeper keeps a push another pass just left

A keeper pass read its state before it took its lock, so a pass starting as another ended could drop the
push that one left to retry. It reads under the lock now. `wt sync keep start` changes the state under the
same lock, and a start whose state cannot be written unloads the job it loaded instead of leaving it running.

## 2026-12-10 20:48 — wt sync wait no longer follows a run that already ended

`wt sync wait <work>` used to replay the last run the worktree ever saw and exit with its code, so a wait
started before the new run took its lock reported the old one as done. The wait now says when that run ended
and with what code, holds on for a run to take a lock in the worktree and follows that one; with none by
`--timeout`, or in a minute without one, it exits 1. A worktree no run has been seen in is held on for the same
way. `wt sync wait <work> --last` prints the ended run and exits with its code. The
"newer run" refusal names the runs that keep no log (`wt up`, undo, push, fixup, the keeper).

## 2026-12-10 20:45 — a hangup ends a run cleanly

A closed terminal or a dropped connection (SIGHUP) now ends every command as Ctrl-C does: git is stopped,
the locks are let go, the way back is printed and `--json` gets its object; exit 129. Before, only
`wt sync fixup` did, and a hangup left a live lock for up to 30 minutes. Under `nohup` a hangup stays ignored,
`wt sync fixup` included.

## 2026-12-10 20:42 — a run pushes only the commit it left

A plain `wt sync rebase`, `wt up` or resume pushed the branch by name, so a commit made while the push
question waited went out unchecked. It now pushes the commit its finish left, and refuses with "moved since
the rebase" when the branch is no longer there, printing the push to run by hand.

## 2026-12-10 20:35 — a sync run stops where it could not read or write its own state

A fold whose recheck cannot put HEAD back at the folded tip now fails there, naming the tip, instead of
going on from the commit the last check ran at. A resume that finds no note of where a layer above the
first starts stops with that, instead of folding as if the layer were every commit replayed so far. With
an owed record that cannot be read, `wt sync steps` and the needs asked before a run count every per-layer
step, as the run itself runs every one. A run, a look or a resume that cannot read git's rebase list, a
commit's tree or part of a fixup's fold says so and stops, where it used to go on as if the list were
empty or the file absent. A union strategy keeps a line that looks like a conflict marker, such as a
heading underlined with seven `=`, on the side it is on. The fixup analysis reads a commit's change the
same whatever your git diff settings are: under `diff.suppressBlankEmpty` it looked for a fixup's
context a line off.

## 2026-12-10 20:30 — wt up --expect holds without --json

Without `--json`, `wt up --expect <token>` took the token and ignored it. It now refuses a run whose plan is
no longer the one `wt status --json` gave the token for, as it does with `--json`.

## 2026-12-10 20:21 — wt sweep keeps a worktree nothing was committed on

Trunk contains a branch from the moment it is cut, so `wt sweep` took a worktree made a minute ago
as merged and removed it, provisioned files and all. A worktree whose branch has no commit of its
own, whether it stayed where it was cut or was brought up to a newer trunk, is now kept, as
`notStarted` in `--json`; `wt remove` takes it. Such a branch with no worktree is still deleted.

## 2026-12-10 20:07 — a git cut off at its deadline can clean up first

A git that ran into wt's deadline was killed outright, which could leave an `index.lock` or a ref
lock behind for the next command to trip on. It now gets the same SIGTERM and short grace a Ctrl-C
gives it, and only then SIGKILL, with whatever it forked.

## 2026-12-10 20:00 — wt remove refuses when it cannot read where a kept branch pushes

Keeping an unmerged branch, `wt remove` checks whether the kept copy would push over a remote
branch that has moved on. A push setting git could not read counted as no setting, which turned the
check off. The removal now refuses, with the problem `staleRoutesUnknown` in `--json`.

## 2026-12-10 19:58 — wt restore keeps a lock it cannot explain

A worktree locked for a `--move-to` folder with no `recovery.json` was unlocked on that alone. When
its checkout or git dir is not where git has it, the record was lost after a move: `wt restore` now
refuses and leaves the lock, which is what keeps `git worktree prune` off the worktree.

## 2026-12-10 19:56 — a failed --move-to says what it left behind

When `wt remove --move-to` or `wt sweep --move-to` failed before the worktree moved, it took its
own lock off without checking that worked, and dropped the lock the worktree had before. It now
puts that lock back, and when its own lock or pins could not be taken off it says so and names the
`wt restore` that finishes.

## 2026-12-10 19:51 — wt migrate lands where it says

`wt migrate` into a destination that already existed as an empty folder put the worktree inside it,
then failed with the branch already renamed. The empty folder is now removed first. Its plan also
says when the worktree's status could not be read, where it said "clean".

## 2026-12-10 19:50 — a tag named like the branch no longer confuses wt remove

With a tag of the same name as a worktree's branch, `wt remove` read the branch as `heads/<name>`,
said it was "already gone" and left it behind. It now reads the branch's real name, as do the port
and Superset registration of a worktree.

## 2026-12-10 19:50 — wt config set no longer breaks a multi-line value

`wt config set` and `unset` refuse, writing nothing, when the key's value spans several lines in
`config.toml`: they edit line by line and used to leave a file that no longer parsed, and exit 0. The
file is now replaced by a rename, so an interrupted write leaves the old one.

## 2026-12-10 19:48 — a second Ctrl-C ends a wt that is stuck cleaning up

After Ctrl-C or SIGTERM, wt cleans up and exits. A second signal now ends it at once, with 128+signal,
where before it was dropped and a stuck cleanup needed SIGKILL. Each git the cleanup runs gets 30
seconds, not ten minutes.

## 2026-12-10 19:46 — removal leaves a worktree a wt sync run holds

`wt remove` refuses, and `wt sweep` keeps, a worktree whose `wt-sync.lock` is live: a run between two
of its steps showed no git operation and its worktree could be removed under it. `--force=lock` goes
past it. `wt migrate` refuses too. In `--json` the reason is the new code `syncRun`.

## 2026-12-10 19:40 — wt sweep leaves a quarantine's pins alone

`wt sweep` no longer drops the pins of a `--move-to` folder it does not find at its recorded path. It
took a folder that was only moved for one that was deleted, and the pins were all that held the
branch's commits. They now go with `wt restore` or `wt purge` only.

## 2026-12-10 19:38 — the sweeps refuse on a config they cannot read

`wt sweep` and `wt refs sweep` delete nothing while `~/.config/wt/config.toml`, or a `ref_*` key in
it, cannot be read. Before, they swept on the default patterns, so a branch your own
`ref_keep_patterns` kept could go. `--dry-run` still plans, and says a sweep would refuse.

## 2026-12-10 19:09 — wt remove puts a lock back when the removal fails

`wt remove` releases a stale git lock, or one `--force` breaks, before it removes a checkout. When git
then refuses the removal, the lock goes back with the reason it had. Before, the worktree stayed, unlocked.

## 2026-12-10 19:04 — a --stack stop with no plan for its layers is put back

A `--stack` rebase that stops at a conflict after its own copy of the rebase list was lost is now put
back, and says the list could not be read back. Before, it was handed over with no plan for the
layers, and `wt sync resume` could only refuse it.

## 2026-12-10 19:01 — a held side branch gives the real reason

When a `--stack` run cannot work out where the rebase put the commit a side branch forks from, the
branch is held for that reason. Before, it said the rebase had planned no marker for the fork.

## 2026-12-10 18:59 — a damaged lock file still holds its worktree

A `wt-sync.lock` that does not say when it was taken now holds its worktree for 30 minutes from when
the file was written, and the refusal says so. Before, it read as expired and the next run broke it
at once.

## 2026-12-10 18:57 — a held layer says when its pin was left behind

A `--stack` run that holds a layer drops the pin it wrote for it. When git would not delete that pin,
the layer's reason now names the refs to delete. Before, nothing said so, and a later `wt sync undo`
took the layer for one the run had moved.

## 2026-12-10 18:55 — a run refuses a branch that moved after it was assessed

`wt sync rebase`, `wt up` and `wt sync` refuse a branch that got a commit between the row the run
printed for it and the run's lock: "changed since triage: <branch> moved". Before, the run rebased
the new tip under the old row's counts and verdict, so `wt up` could meet a conflict it had ruled out.

## 2026-12-10 18:55 — a fold of a plain branch runs fold: owner steps

`wt sync rebase <work> --stack --autosquash` no longer refuses a branch with no layer branches because
trunk declares a `fold: owner` step. The step runs over the whole line, and an owed one names
`wt sync steps <work>`.

## 2026-12-10 18:54 — wt sync undo resets only the branch it means

`wt sync undo` reads the worktrees again once it holds their locks and undoes nothing when a branch
of the run is no longer where it was: switched away in its worktree, or checked out in one meanwhile.
Before, it could hard-reset whatever branch the worktree had been switched to.

## 2026-12-10 18:50 — a run rebases only the branch it selected

`wt sync rebase`, `wt up`, `wt sync` and the keeper refuse a worktree that was switched to another
branch after the run selected it. Before, the run rebased the branch it found there and recorded the
result under the one it had selected, so `wt sync undo` had nothing to put back.

## 2026-12-10 18:40 — wt up moves a stacked branch with nothing of its own

With `--onto` a branch other than trunk, a branch with no commits of its own that is behind it is now
moved to it, also when that base was rewritten (`--upstream <old tip>`). It was skipped as having
nothing ahead and left on the old commits. `wt sync undo` takes the move back. Onto trunk it is still skipped.

## 2026-12-10 14:55 — a --stack run with owed steps can still be pushed later

`wt sync rebase --stack` that ends with steps owed now records its leases and tips. `wt sync push
--stack` refuses until `wt sync steps --stack` has run them, then sends them. A "moved since the run"
refusal now names the run and what to do.

## 2026-12-10 10:30 — --layer may name the top of the line

`wt sync <top> --stack --layer ...` takes the line's own branch among the named layers, so naming every
layer, the top included, says "exactly these". Before, it said the top was no such local branch.

## 2026-12-07 10:24 — a fold keeps its commits' messages when git drops a group's last fixup

A fixup that ends up empty, because a stop's resolution or trunk already has its change, no longer
leaves git's squash template ("# This is a combination of 2 commits.") as the message of the commit
it folds into. A fold that still ends with such a message is refused before any layer moves or push.
git's own messages during a run's rebase are now in English.

## 2026-12-07 10:13 — a fold tells a fixup's moved context from a change it needs

When a fixup folded low on the line lacks only its context there, and the lines it changes are at its
target, the look, the stop and the plan say so and offer the resolution: keep the fixup's lines on the
target's context. Moving the hunk to the later commit stays "not a resolution" only where that commit adds
a line the hunk changes; where wt cannot tell, it says so. `--json` has it as `change` on each gap.

## 2026-12-06 10:55 — wt sync steps keeps a step's output inside the branch

`wt sync steps` replays from the base the last run rebased onto, not from trunk, so a branch cut from
another branch no longer folds a step's output into that branch's commits. It names the base it uses
before it replays, and says when it fell back to the stack parent's or trunk's merge-base.

## 2026-12-06 09:45 — wt sync --help lists wt sync order

The overview now names `wt sync order`, which moves a whole commit of a `--stack`
line next to another, into that commit's layer, on the next fold.

## 2026-12-05 17:50 — a branch with no layers can be reordered

`wt sync order` now takes a plain branch, and `wt sync rebase <work> --stack --autosquash` moves
the commit in place, with the look, token, checks, resume, undo and push of a stack's reorder.
As on a stack, a line with an `order!` commit takes no `fixup!` or `move!` beside it.

## 2026-12-05 14:45 — fixups fold in place on a branch with no layers

`wt sync rebase <work> --stack --autosquash` now folds a plain branch's `fixup!`, `squash!` and
`amend!` commits in place, with the checks, guard, resume, undo and push of a stack fold. The
look shows what it will do. A line with nothing to fold, a `move!` or `order!` commit, a
`fold: owner` step or `--onto` is refused before anything moves. Restart advice after a stop now
repeats the fold command you ran.

## 2026-12-05 12:15 — a stack that was not verified is not pushed

A `--stack` run or resume pushes the line, now or later, only when its finish verified it: not
after a failed finish, a refused content check, a lost stack record or a commit made since. A
resume whose record is gone refuses before it replays anything, and names the `wt sync undo`
that fits. A stack's line is no longer offered as a `git push` of its own: `wt sync push <work>
--stack` pushes it, from what the run recorded.

## 2026-12-04 08:25 — `wt cd 56` goes to a pull request's worktree

`wt cd`, `exec`, `attach` and `find` take a pull request number, `56` or `'#56'`, and resolve it
to the worktree of this repository on its head branch; with none there they name `wt pr checkout`.
A number is no longer searched for in other repositories.

## 2026-12-03 20:45 — `wt sync order` writes the move for you

`wt sync order <work> <commit> --before <commit>` (or `--after`) checks the move
as the fold would and writes the `order!` commit. Nothing moves until the fold.

## 2026-12-03 20:15 — a stack fold can move whole commits

`wt sync rebase <work> --stack --autosquash` now takes empty `order!` commits
that move a commit before or after another, in place, also into another layer.
`wt sync <work> --stack --autosquash` shows each move and prints the run command
with `--expect`.

## 2026-12-02 08:16 — An interrupt also stops a command that is just starting

Ctrl-C, or another signal wt handles, that arrived in the instant a git, script
or deferred step was starting could leave it running after wt had exited. wt now
waits for it to be registered and stops it with the rest.

## 2026-12-01 13:50 — a stack push creates a new layer

`wt sync push <work> --stack` and `wt sync rebase --stack --push` create a new layer's remote
branch in the same atomic push once `wt sync push-to` records where it goes. A layer left out
for want of that is told the command, and stays recorded so the next push creates it. An
emptied layer, or one wt published whose remote branch was deleted, is not created.

## 2026-11-30 08:17 — A run checks no commit it leaves unchanged

A fold no longer runs each_commit checks at a commit it leaves as the very
commit it was, also below the first fixup in a layer it changes, and says how
many it passed over. Where a step owed from an earlier run runs at a layer, that
layer's tip is now checked in the default mode too. A run over a long line also
spends far less time at each of its stops.

## 2026-11-30 08:04 — a fold holds its fixups to the commits they were read to name

`--stack --autosquash` refuses, moving nothing, when a tag or ref a fixup names moves before it
rebases. A resume no longer reads those names in the main checkout, and the way out of a moved
hunk is `wt sync fixup <commit>`, which works where two commits share a subject.

## 2026-11-30 07:58 — commits added at a `--stack --edit` stop are carried

They join the stopped commit's layer, also when picked with `git cherry-pick A B`, and the end names
them. A refused run now keeps each layer's end beside the kept line, prints each layer's old tip and
that end, and the command that removes what was kept.

## 2026-11-28 16:37 — a fold closes each fixup it could not analyse

A run or resume of `--stack --autosquash` ends with one line per fixup that was `not analysed` or
ahead of its context: where git folded it and whether the checks passed there (or only at the layer
tip), or `still unverified:` and why.

## 2026-11-28 16:21 — `wt sync fixup --by-owner` commits each change to the commit that owns it

It makes one `fixup!` for each commit of the line whose lines the worktree changed, says whether
each folds, and lists what it leaves and why. All of them are committed or none; `--dry-run`
shows it first.

## 2026-11-28 13:51 — `log.showSignature` no longer confuses wt

With it set in your git config, wt read signature checks as part of what `git log` told it. wt's
own reads now leave them out.

## 2026-11-28 12:54 — `wt sync fixup <rev>` commits a fixup that names one commit

Commits what is staged as a `fixup!` of that commit of the line, by its id where the subject is
shared, so the fold does not refuse it later. Unstaged changes stay and no commit hook runs;
`--dry-run` shows it first.

## 2026-11-28 12:54 — `wt sync owner` says which commit owns some lines

`wt sync owner <path>:<from>-<to>` names the commits of the line that last changed them, and
their layers. `--into <rev>` says whether a change there folds into an older commit, and if
not, which later commit carries its context.

## 2026-11-28 12:43 — Run a fold's checks without moving anything

`wt sync <work> --stack --autosquash --each-commit=targets` replays the fold on a scratch copy
of the repository, runs the checks the real run would at every layer tip and fold target, and
lists every failure with its log. Exit 4 when a check fails. Nothing in your repository moves.
`--json` has the results in `fold.checks` (sync 1.21.0).

## 2026-11-28 10:05 — A fold's look says what becomes of every fixup

`wt sync <work> --stack --autosquash` now ends its list of folds with a summary such as
`fold: 7 fixups, each applies at its target`, or counts the ones ahead of their context, in
conflict or not analysed, naming the last two. `--json` has the same counts on `fold` (sync 1.20.0).

## 2026-11-28 09:43 — A stack push no longer refuses over leases a hand push made stale

When unpushed `--stack` runs took different leases for a branch and the remote is at the newest
run's, `wt sync push --stack` (and a run's own push) now goes over that lease and says so in one
line. Anything else is refused in one line, printed once; `--dry-run` lists the branches, and now
asks git for a dry run of the push and fails where git would refuse it.

## 2026-11-28 09:43 — A `--stack` run no longer prints a push that publishes your local top branch

The run ends with `push: wt sync push <work> --stack`. A `git push` of the line's own branch is
printed only when the run saw its remote branch, a destination is recorded, or with `--push-line`.
A record no push takes ends pointing at `--dry-run` instead.

## 2026-11-28 09:43 — A new layer with no push target is told the command its siblings imply

When the other layers' recorded targets follow one pattern and the matching remote branch exists,
the run prints the `wt sync push-to --branch` command, and the count of what is left unpushed
names every layer with nowhere to push. Nothing is recorded for you.

## 2026-11-28 06:52 — `wt sync` run results are summaries by default

`--json` on `wt sync rebase`, `resume`, `undo`, `steps` and `push` now holds only the stack rows
that need attention, counts the rest and prints on one line; add `--full` for every row.
It is `sync-run` schema 2: update any program that reads it, a git client included, before installing
this wt, or it may refuse to start.

## 2026-11-28 06:20 — A diverged line on trunk is no longer folded without `--allow-diverged`

A fold (in place or `--onto`), `--edit` and `wt sync steps` rewrote a line already on trunk even
when its own remote had commits it never had. They now refuse, and the look says so.

## 2026-11-28 06:20 — A fold's look and needs match what the run does

A fold's look lists the checks the run may make (`up to N` where unsure), refuses for an unmet
need or an unknown fixup as the run does, and names a command with the look's options. Needs of
trunk-only paths and unchanged layers no longer refuse a fold.

## 2026-11-28 06:12 — `wt sync push --forget` accepts `--yes`

`wt sync push <work> --stack --forget --yes` now works as without `--yes`, since `--forget`
never asks. `--forget` with `--push-line` is still refused.

## 2026-11-28 06:08 — A fold look resolves fixup revisions in the line's worktree

`fixup! HEAD~1` is now read as the run reads it, in the worktree of the line: the look no
longer refuses a fold the run makes, and names the fixups ahead of their context. A resume
goes on with what its run found, so a later stop at such a fixup is still checked.

## 2026-11-27 22:33 — An in-place fold no longer replays onto trunk

`wt sync <work> --stack --autosquash` is faster: neither the look nor the run replays the line
onto trunk. A line divergent from trunk can now be folded in place. A run given `--if-ready` or
`--expect` still replays, and refuses as before. The look now also refuses a line with no layer,
and warns of a need that only a commit below a checked-out layer has, as the run does.

## 2026-11-27 12:30 — Default repository roots no longer name one person's folders

- With no `WT_ROOTS` and no `[roots]` in the user config, commands across
  repositories now look in `~/src`, `~/code` and `~/Git`. Set `[roots]` (`wt
  config`) to name your own.

## 2026-11-27 12:20 — `wt sync` says what it is doing while it looks

A look prints a line on stderr for each phase, from the fetch to the `each_commit` checks,
and for one worktree counts the commits as it replays them (`replaying onto origin/main
60/121`). stdout is unchanged. `--json` and `--all` looks stay silent.

## 2026-11-27 12:20 — A fold look names a refused fixup at once

`wt sync <work> --stack --autosquash` now checks the fixup targets before the slow replay and
context analysis. A target the run would refuse is named on stderr straight away (`wt: unless
something else stops it first, the run will refuse the fold: …`); the look then finishes as before.

## 2026-11-27 12:20 — `wt sync --help` shows a stack look

The examples include a stack held on one line:
`wt sync top --stack --autosquash --layer 'feat/*'`.

## 2026-11-27 12:12 — A fixup of a file an earlier fixup creates is analysed

A fold's look no longer says "not analysed" for a fixup whose context an earlier fixup
adds, when the fold is clean up to it. Where wt still cannot analyse a fixup, the note says
whether the fold in place conflicts there or wt cannot tell. Where the fold's order does not
confirm the commit a warning names, a note says so and a stop offers no retarget. A warning
for a fixup the fold in place applies says it does. A fixup's target is found by subject before
revision, as git does.

## 2026-11-27 12:12 — An ambiguous `fixup!` subject is refused with the ids to use

The refusal says to reword it to `fixup! <id>` and gives the ids the run would take, and
names the commits it would still refuse.

## 2026-11-26 11:53 — A `move!` commit folds with `--onto`

`wt sync rebase <work> --stack --autosquash --onto <ref> --each-commit=targets` moves
the part as it replays the line onto `<ref>`; the tip is what that run gives without the
move. It refuses, moving nothing, when `<ref>` carries the target or source, changes the
part's context or conflicts with the line: rebase without the `move!` commit first.
`wt sync <work> --stack --autosquash --onto <ref>` shows the moves or the refusal.

## 2026-11-26 10:05 — wt doctor and wt sync doctor print JSON, and write nothing

`--json` on `wt doctor` (with `--all` too) and `wt sync doctor` prints one record per finding:
id, status (ok, warn, fail or unknown), detail and fix; exit 1 on any fail. Both take
`--repo <path>`. `wt doctor` no longer writes in `.git` to test the pull request cache,
`wt doctor --all` counts a `.wt-sync.yaml` that does not parse, and a launchd that does
not answer in 10 s is said so, not reported as a keeper that is not loaded.

## 2026-11-26 10:00 — Move hunks of a file, and `wt sync move --json`

A `move!` commit can move some hunks of a file, not only whole paths:
`wt sync move <work> --lines <path>:<from>-<to> --from <commit> --into <commit>`,
lines counted in the file as `--from` leaves it. A range must take each hunk it
touches whole, or the move is refused and names the hunk.
`wt sync move --json` prints the commit written, or why none was.

## 2026-11-25 22:06 — Move part of a commit into an earlier one during a fold

A `move!` commit moves whole paths of a later commit into an earlier one in the same
`wt sync rebase <work> --stack --autosquash --each-commit=targets` fold: the earlier
commit gets them, the later one no longer changes them, and the tip stays as it was.
`wt sync move <work> <path>... --from <commit> --into <commit>` writes it for you.
The run proves the move in the object store first and refuses, moving nothing, when
the part does not apply at the target or a commit in between conflicts with it.

## 2026-11-25 15:35 — A resume never pushes a run started with --no-push

`wt sync resume` keeps the run's `--no-push`, or a resume's, through every stop and retry: `--yes` or a yes
to the question no longer pushes it, and the resume says so; `--push` on the resume
still does. A run or resume that pushes a stack now also sends the layers earlier
unpushed runs of the line moved, under the checks `wt sync push --stack` makes,
so origin never ends up with the stack half old and half new; when it cannot
show it sends them all, it pushes nothing. In `--json`, a layer
the push sent no longer carries a `pushCommand`.

## 2026-11-25 14:25 — Drop a stack commit trunk already carries, reworked, at its stop

A conflict stop at a commit trunk may carry reworked, under its subject and author,
now names trunk's commit and offers `wt sync resume <work> --drop <commit>`: it
takes trunk's side of the files both commits change and keeps the rest of the
commit, dropping it when nothing is left. Nothing is dropped unless you name it.
Files it replaces are kept first under `refs/wt-sync-kept/<branch>/<epoch>-drop`;
it refuses symlinks and files staged one way and changed another; `wt sync undo`
puts it all back. Also: undo puts back a layer cut after its files moved, a retried resume
counts a check-stop fix once, and a fix commit is counted only in the layers
that really hold it.

## 2026-11-25 14:00 — The push of a stack's record covers every layer

`wt sync push --stack` checks every layer of the line before it pushes. A layer it
does not send must stand where the run left it and level with its remote branch;
otherwise the push refuses, names the layer and what is true of it (a run moved it
and recorded no push, or the runs left it unchanged but it was already off its
remote), and pushes nothing; `--push` on the run itself does the same for a layer
it left unchanged. A resumed run keeps every layer it moved, before and after a
stop. A run or resume whose layer moves stop part way pushes nothing and
keeps no record; `wt sync undo` puts it back, and a retry refuses on the cut move,
ref-only moves included, instead of moving it again. A record from an older wt is
refused.

## 2026-11-25 13:00 — A fix made at a check stop passes the fold's content check

When `wt sync rebase --stack --autosquash --onto` stops because an `each_commit`
check failed, a fix you amend into that commit, or commit on top of it, no longer
fails the content check at the end of the fold: it is merged into the line the
result is compared to, across repeated stops and earlier conflict resolutions, and
its paths are named. Anything else that differs, in the fixed file or another,
still refuses. The fix is kept with the handover, so a retry after a failed finish
still takes it; a fix commit is still counted after a fold step rewrites it, and in
the plans of side branches above it. A fold in place still takes no change.

## 2026-11-25 12:00 — The unpushed line counts what the push sends

The closing line of a `--stack --no-push` run counts the branches
`wt sync push --stack` will send, says "them" for more than one, and names the
line's own branch when it goes only with `--push-line`.

## 2026-11-25 10:30 — The restack look lists every likely stop

`wt sync <work>` and the look before `wt sync rebase` now list the commits after
the first stop that change a file trunk changed too, grouped by file, so a file
that comes back at several commits is said so up front. They are likely, not
certain: git may merge them. The look also names a stack commit that trunk
carries with the same subject and author, and wt still keeps and replays it.
`--json` adds `likelyStops` and `reworkedOnTrunk` to each worktree (sync 1.16.0).

## 2026-11-25 09:30 — The look at an in-place fold shows the fold

`wt sync <work> --stack --autosquash` without `--onto` now describes the run it
previews: which fixups fold into which commits and layers, and which layers stay
and which get new commits. It no longer prints the rebase onto trunk that run
never makes (the behind count, `contested`, the predicted stop). With `--onto`
the look is as before. `--json` gains `fold` (wt sync 1.15.0).

## 2026-11-25 09:00 — The fold preview names context that comes from an earlier fold

A fixup whose context only appears once a fixup of a later commit is folded in,
together with the commits between the two targets, used to be reported as "not
analysed". `wt sync rebase --stack --autosquash` now replays that fold and those
commits, and names the commit the context first appears at, so the stop is
known before the run. A replay that conflicts is still "not analysed".

## 2026-11-24 13:00 — Unchanged layers are not checked again

`wt sync rebase --stack` no longer runs the `each_commit` checks and the per-layer
steps at layers it leaves as they were: a fold in place skips every layer below its
lowest target, and says so once (`layers 1-14 unchanged: their checks and steps
skipped`). A step the last run left owed still runs there. `wt sync steps` keeps
the `--each-commit` of the run that owed its steps and takes the flag, and says
which mode it runs under. The closing line now reads `15 branches left unpushed`
and says how many were already unpushed before this run. `sync-run` 1.26.0:
`layerSteps[].result` can be `untouched`.

## 2026-11-24 11:40 — The fold preview analyses more fixups, and folded fixups stay quiet

`wt sync rebase --stack --autosquash` now says, for a fixup whose context a fixup of a
later commit adds, which commit it needs, instead of skipping it. A fixup it still
cannot analyse says how many files and hunks lack context and how many later commits
add it. After a stop and `wt sync resume`, a fixup the rebase folded is no longer
reported as missing; a fold wt did not see run into its target is named `not confirmed folded`.

## 2026-11-23 12:30 — Unpushed runs of a line add up

Two `--no-push` runs of one `--stack` line before a push no longer replace each
other: the record keeps both, and `wt sync push <work> --stack` sends each branch
to the newest run's tip over the oldest run's lease, so the lower layers an earlier
run moved go with the upper ones. `--dry-run` names the run each branch came from.
If the remote moved between the runs, that branch is refused and named; nothing
moves. `wt sync undo` takes back the last run only and says earlier ones are still
recorded. `wt sync push <work> --stack --forget` drops the record and nothing else
(`sync-run` 1.25.0).

## 2026-11-22 23:55 — Stack pushes reach layers that push under another name

`wt sync push-to --branch <branch> [<remote>/<branch>]` records where any local
branch pushes, with a worktree or not; a quoted pattern does it for every match
(`--branch 'tmp/layer/*' 'origin/feat_wt/*'`), `--unset` and `--dry-run` work
with it. A stack push (`--push`, `wt sync push --stack`) then pushes such a layer
to its recorded branch over that branch's lease. The line's own branch is left
out, and named, when pushing it would create its remote branch: `--push-line`
includes it. `--dry-run` shows each branch's rule (`sync-run` 1.23.0).

## 2026-11-22 23:30 — a fold takes what you resolved at a stop

`wt sync rebase --stack --autosquash --onto <ref>` no longer refuses a layer
move because a conflict you resolved by hand differs from git's textual merge
(for example, dropping a call to a method trunk deleted). The files you
resolved at a stop wt handed over are taken as you resolved them, and the run
says so; every other file is still held to the old line, and a change to a
resolved file after the stop is refused. `fold.guard` gains `resolvedAtStop`
when any were taken (`sync-run` 1.24.0).

## 2026-11-22 22:40 — wt sync push <work> --stack: push a line you rebased with --no-push

After `wt sync rebase <work> --stack --no-push` (or a no to the question), the
moved layers and the line can be pushed later, once you have checked the result:
`wt sync push <work> --stack` sends them in one atomic push per remote, over the
leases the run recorded, and fetches nothing. It refuses before pushing when a
branch moved since the run, a remote moved the leases are stale for (nothing
on that remote moves), or there is nothing recorded. `--dry-run` lists what it
would push, `--yes` skips the question, `--json` gives `stack.push` as a run
does (`sync-run` 1.22.0). `wt sync undo` and a new run of the line drop the record.

## 2026-11-22 22:10 — wt new cuts from the newer of local trunk and origin

`wt new` now fetches trunk first, as `wt sync` does (`--no-fetch` skips it, and
a failed fetch is one line, not a stop). If local trunk is behind
`origin/<trunk>` it cuts from origin's, and brings local trunk up to it when
no worktree has it checked out; a checked-out trunk is left alone and the line
says so. Diverged trunk warns and is cut from as before. A line names the
commit it cut from and why. `--dry-run` shows the same, and `--base` is
unchanged. `--json` adds `baseSource` (`new-plan` and `new` 1.3.0).

## 2026-11-22 20:50 — wt remove: a kept copy no longer pushes over a remote that moved on

When `wt remove` keeps an unmerged branch under a new name, it now checks the
remote branches the copy could push to, as last fetched. Where one has commits
the branch lacks, the kept copy loses the push setting and upstream that sent
it there, and the plan and result say so; `wt sync push-to <name> <remote>/<branch>`
sets it again. What git itself would still do is said too. A `+` push refspec
that would force it refuses the removal before anything changes. The commits
stay on the branch. `--json` adds `staleRoutes` (`remove-plan` and `remove` 1.6.0).

## 2026-11-22 12:40 — wt sync rebase --stack --push pushes the whole stack at once

With `--push` (or a yes to the question), a `--stack` run, and the push a
`wt sync resume` ends with, now push every moved layer and the line's branch in
one `git push --atomic` per remote, each over a lease on what the remote held
when the run began. If one lease fails nothing on that remote moves and the run
names the branch that moved under it; every local branch stays where the rebase
put it, and `wt sync undo` still puts the line back. Held layers and layers with
nowhere to push are named and left out. `--json` gives each pushed branch's
remote, lease and new commit under `stack.push`.

## 2026-11-21 19:05 — wt sync no longer takes --rebase, --resume or --undo

The verbs spelled as flags at the end of a `wt sync` line are gone, with the
flags only they read (`--yes`, `--push`, `--force`, `--expect` and the rest):
`wt sync --rebase` is an unknown flag now. Type `wt sync rebase`, `wt sync resume`
or `wt sync undo`, which take every flag they took. gittree drives the
subcommands since its PR #74.

## 2026-11-20 12:10 — wt sync --stack leaves a dirty stray branch alone

Without `--layer`, a branch that has no commits of its own (its tip is the
line's tip or another layer's) and uncommitted changes to tracked files in
another worktree is no longer taken as a layer and held: it is listed as not
taken, with why. `--layer` still takes it, by name or by pattern.

## 2026-11-20 12:00 — wt sync wait: wait for a long run in the background

`wt sync wait [<work>] [--timeout 9m]` waits for the `wt sync rebase`, `steps`
or `resume` running in a worktree, shows what the run prints (the checks, the
steps, the stops, the timing summary) as it goes, and exits with the run's own
code. On `--timeout` it exits 124 and the run carries on; run it again. Each
run now keeps a copy of its output under `.git/wt-sync-logs/` for it to follow.

## 2026-11-20 10:30 — a long run keeps its worktree's lock

A `wt sync` run's lock used to lapse after 30 minutes, so a fold that ran longer
could be joined by a second run on the same worktree. Now a lock whose process
still runs never expires, however old; the 30 minutes apply only once that
process is gone. A refused run says the process is still running, and
`wt sync doctor` names such a lock live, with no fix: stop the process to free it.

## 2026-11-19 16:10 — bullet-union: both sides' new list items, kept

A new conflict strategy for a Markdown bullet list that both sides only add to,
such as a README's prerequisites. Declare `strategy: bullet-union` for the file
in `.wt-sync.yaml`: trunk's items stay, then the branch's new items follow, each
once, nested lines moving with their bullet. A removed or reworded item is still
yours to decide. See `docs/sync-declaration.md`.

## 2026-11-19 16:10 — --layer takes a pattern

`wt sync --stack --layer 'tmp/layer/*'` takes every local branch the pattern
matches whose tip is on the line, so a stack of nineteen layers is one flag
and a stray branch on the line's tip stays out. `*` crosses a slash, as in
the backup patterns; quote it. A pattern never takes a backup name and lists
a match off the line as not taken; one that takes no layer is refused before
anything moves. Several layers are repeated `--layer` flags.

## 2026-11-19 16:05 — --each-commit=targets checks a fold where it changed

`wt sync rebase --stack --autosquash --each-commit=targets` runs the `each_commit`
checks at each layer's tip and at each commit a fixup folded into, and nowhere
between: a fold that touches a few commits of a long line is checked about once
per layer plus once per fixup, not once per commit. It is for a fold in place;
with `--onto`, `--edit` or no `--autosquash` it is refused, and `tips` is the
choice there. `--json` carries `targets` in `eachCommit` (sync-run 1.19.0).

## 2026-11-19 15:58 — wt sync says how long each check and step took

Every `each_commit` check, rechecks included, ends with its time (`✓ <name>  12s`, or on its failure
line), and every per-layer step's result line carries its time. A run and a
resume end with a summary: the wall time, how many times each check and step ran
and the total, and the slowest three with their commit or layer. A resume says
its numbers cover only what it ran. `--json` has the same as `timings` and
`elapsedMs` (sync-run 1.20.0).

## 2026-11-19 15:54 — a fold in place says so, and says when its tree check passed

`wt sync rebase --stack --autosquash` (and `--edit`, `wt sync steps --stack`) now
heads its output "folds <line> in place on its own base <sha>" with where the
declaration is read from, and no longer prints a "contested" stop for a conflict
with trunk that an in-place fold never meets. When the fold's tree check passes it
prints `✓ tip tree equal to <old tip>`, naming the step paths it left out. `--json`
(sync-run 1.18.0) gains `fold` on the participant: the base and what the check compared.

## 2026-11-19 12:45 — the --stack look shows the top, and twins move together

`wt sync <top> --stack` now lists the top itself as the last layer, with its
own commit count. Two side branches on one commit are siblings, no longer one
"on" the other with 0 commits: they move together onto one new commit, or are
held together. A held branch says once, briefly, what holds it ("a process in its
worktree: bash (pid 31227)") and what frees it.

## 2026-11-19 12:30 — wt new and wt list show a worktree's devports address

Where devports is installed, `wt new` prints `https://<name>.<domain>` for each
app of the new worktree that `devports config --json` gives a domain, where its
dev server will be reached; `wt new --json` has them as `addresses`. `wt list` gets
an ADDRESS column for worktrees whose server is running now, matched by
checkout, so same-named worktrees never share one, and left out, with a line
saying so, where it would not fit the terminal. No devports, no change.

## 2026-11-19 10:20 — --alone no longer moves branches in no worktree

`wt sync rebase <work> --alone` promised that only the named branch moves, but
a branch in no worktree that sat on one of the replayed commits was moved
along with it. It now stays where it was and is listed as left alone, in the
output and in `leftAlone` of `--json`.

## 2026-11-19 09:47 — --stack carries the branches cut from the line

`wt sync rebase <top> --stack` now also moves what hangs off the line: a branch
cut from a commit in the middle of it goes onto that commit's rewrite, one
stacked on it follows, and one above the top goes onto the new top, worktrees,
undo and all. `wt sync <top> --stack` lists them. Backups stay put; a branch
that cannot move is named with the exact command. `--no-side-branches` opts out.

## 2026-11-19 09:31 — backups made on purpose are kept, safety copies still swept

`backup/*`, `backup-*` and `*-backup` are deliberate backups now: `wt refs sweep`
lists them as kept and never selects them (not by age, not for being contained,
not with `--only`), and `wt sync --stack` and `wt up` still leave them alone.
`safe/*`, `safety/*` and the like, and `prefold/*` tags, are swept as before.
The new `ref_keep_patterns` setting holds the kept names and wins over
`ref_sweep_patterns`. Plain `wt sweep` keeps a merged deliberate backup too, and its
worktree (sweep-plan 1.7.0, kept code `deliberateBackup`). `wt refs sweep --json` gains `keepPatterns` and the `kept`
code `deliberateBackup` (refs-sweep-plan 1.1.0). Names to use: docs/worktree-conventions.md.

## 2026-11-19 01:35 — wt up moves the branches between a stack's worktrees

In a stack where only some branches have a worktree, `wt up` (and `wt sync
rebase`) used to rebase the worktrees and leave the branches between them on the
old commits, without a word. They now move with the rebase, are pinned for `wt
sync undo`, and show in `--json` as `layers`. One it cannot move safely is left
and named; `wt status --json` lists them too.

## 2026-11-18 23:31 — --stack leaves every backup branch alone

`wt sync --stack` now recognises a backup branch the way `wt refs sweep` does,
where `*` crosses a `/`: `backup/2026-11-11/desk-ux` and `feat/x-backup` are
listed as backups and never moved, and are taken as layers only with `--layer`.

## 2026-11-18 23:30 — a layer's end follows a dropped or folded last commit

In a `--stack` run, a layer whose last commit the rebase drops as empty (a
`take-trunk` lockfile commit, say) now ends at its last commit that stays, or
where the layer below ends when none does; the layers above are not affected,
and the layer's line names the dropped commit and where the layer ends. A layer
ending on a `fixup!`, `squash!` or `amend!` commit, the line's top one included,
is no longer refused: autosquash folds it and the layer ends at its last commit
of its own. A layer whose new tip disagrees still moves nothing.

## 2026-11-18 23:09 — needs: env:<NAME> refuses a step that lacks its token

A step can now declare `needs: [env:GH_PACKAGES_TOKEN]`. The run checks that the
variable is set and not empty (never its value) before anything moves, and
refuses naming the variable and the step, or owes the step with `--allow-owed`.
`wt sync doctor` shows a `needs` row for it.

## 2026-11-18 21:45 — a fold names the fixups moved ahead of their context

`wt sync rebase --stack --autosquash`, and the look `wt sync <work> --stack
--autosquash`, name each fixup hunk whose context only a later commit adds,
with that commit, before anything replays; the run still goes ahead. A stop
there says why instead of "same hunk both sides" and suggests undo and
retargeting the hunk. `wt sync resume` refuses a resolution that drops the
fixup's lines (`--allow-dropped` goes on). `sync` is 1.11.0, `sync-run` 1.14.0.

## 2026-11-18 21:30 — wt sync rebase --alone rebases one worktree of a stack

`wt sync rebase <work> --alone` rebases that worktree only, as a throwaway copy,
and takes none of the worktrees stacked on the same history: a dirty one no
longer refuses the run, and none of them is moved or touched. Each is named as
left on the old commits, and `--json` lists them as `leftAlone`. With `--stack`
(and `--autosquash`) a copy of a line is folded as ever and no layer branch or
worktree is moved or held. `wt sync <work> --alone` shows who it would leave;
`wt sync undo` puts back only what moved.

## 2026-11-17 10:27 — resume --adopt takes over a rebase finished by hand

`wt sync resume <work> --adopt` takes over a rebase you finished with
`git rebase --continue` and then committed on top of, when the branch's reflog
proves that shape. It keeps the tip under a ref first, moves the layers by the
run's own markers, leaves your commits on top and names them, runs the deferred
steps and checks every layer's tip. What fails is owed. A plain resume that
refuses this shape now says `--adopt` is there.

## 2026-11-17 08:30 — list-union merges next to a blank line and inside one line

`list-union` no longer refuses a conflict because trunk added a blank line or
a second `include` beside the list line. Trunk's lines stay as they are, and
each module the branch added goes at the end of the trunk line it belongs to;
a line of the branch's own stays its own line. A removal is still refused.

## 2026-11-17 08:05 — check only each layer's tip, or not at all

`wt sync rebase --each-commit=tips` runs the `each_commit` checks only at the
tip of each layer of a `--stack` line (at the branch's tip without it), for a
line whose commits do not compile one by one. `--each-commit=off` runs none.
The commits left out are not owed, so you give up bisecting the line for that
run; the plan, the end of the run and `--json` (`eachCommit`) say which mode
ran. A resume goes on with its run's mode. `sync-run` is 1.11.0.

## 2026-11-17 06:59 — a rebase names the commits it left nothing of

`wt sync rebase` and `wt sync resume` now say, one line per commit, which
commits they set out to replay that left no commit (trunk had the change, or a
conflict was resolved to trunk's side), with the layer for a stack; `--json`
has them as `emptied`. A `test_paths:` list in `.wt-sync.yaml` also names the
commits whose replay kept only tests (`testsOnly`). A report, not a stop.

## 2026-11-16 19:24 — an edit stop moves a fix down a stack

`wt sync rebase <top> --stack --edit <rev>` replays the line in place and
stops at `<rev>` for you to amend: a fix a later commit already carries moves
down to where it belongs, and every layer follows. The later commit shrinks
to its own part or is dropped, and a conflict is a stop like any other.
Before anything moves the line must equal the old one with your change merged
in; the end names the commit and the paths you changed. Undo keeps the amend.

## 2026-11-16 17:55 — one run folds a stack's fixups and lands it on trunk

`wt sync rebase <top> --stack --autosquash --onto <ref>` folds the line's
fixups and moves it onto `<ref>` in one replay, so trunk's scripts are in every
replayed tree and each `each_commit` check runs once. `--autosquash` alone
still folds in place. There, a check whose script the replayed tree predates
(`bin/check.sh`) is no longer run to exit 127: it is reported as not checked
and owed, like an unmet `needs:`; the debt survives a conflict handover and
resume. A fold, in place or onto a target, refuses a fixup that names no
commit to replay, or more than one, or one the target already carries; the
fold onto a target also refuses a feature hunk lost in a file the target
changed.

## 2026-11-16 17:24 — a resume that meets a new conflict stops like any stop

A fixup that conflicts after `wt sync resume` no longer ends with "no record of
what it was applied on". The resume hands it over: a fresh plan and state for
the new stop, and `wt sync resume` goes on from there. The commit a resolved
stop completes, with its fixups, is now checked by the `each_commit` steps
before the run moves on, where it used to be skipped.

## 2026-11-16 16:40 — an each_commit step can retry before it stops the run

A step in `.wt-sync.yaml`'s `each_commit:` takes an optional `retry:` command,
run at the same commit only when `run` fails, for build output that is stale
from the commit before (`./gradlew ... --rerun-tasks`). If it passes, the
check passes and the rebase goes on, and the progress says so. If it fails
too, the stop names both and shows the retry's output.

## 2026-11-13 20:32 — wt lives at github.com/anlindstrom/wt

The repository moved to the anlindstrom organisation. Install with
`mise use -g github:anlindstrom/wt`, then remove the old
`github:anders-lindstrom/wt` entry; the old address still redirects. The
schema `$id` URLs point at the new home, and `install.sh` still upgrades a wt
built before the move.

## 2026-11-12 23:09 — wt sync rebases onto any ref with --onto

`wt sync <work> --onto <ref>`, `wt sync rebase <work> --onto <ref>` and
`wt up --onto <ref>` look at and rebase onto an integration branch, a release
branch or another feature branch, with everything a run onto trunk has; the
declaration still comes from trunk. `--upstream <ref>` moves a layer off one
branch onto another. `--json` gains `target`.

## 2026-11-12 19:50 — Rebase onto trunk with wt sync first

The worktree conventions now send a rebase or restack onto trunk through
`wt sync` in any repo whose trunk declares a `.wt-sync.yaml`, stacks
included. Plain git is for repos without one and other bases; a gap is an
issue on wt, not a fallback.

## 2026-11-12 19:05 — A generated file is regenerated at every layer of a stack

A step in `.wt-sync.yaml` with `each: layer` runs at the end of every layer of
a rebase, and with `fold: owner` its output is folded into the commit of that
layer that owns the file, proved before the rebase goes on; every layer's PR
then passes its generator check. `wt sync steps <work>` runs what a run left
owed, once Docker answers again, without rebasing onto trunk.

## 2026-11-12 12:04 — A stack on one line is rebased once

`wt sync rebase <work> --stack` rebases the line under a tmp branch once and
moves every layer branch on it to its new tip, checked first; a worktree
that is dirty or that a process or session works in is held with the
command that moves it. `--autosquash` folds review fixups in place.
`wt sync <work> --stack` lists the layers first; `wt sync undo` puts it all back.

## 2026-11-12 10:51 — Version lines a branch adds no longer stop a rebase

`owned-line` pairs version lines by where they sit in the file (the
lines they nest under), not by their order. A pick that adds an API's
version beside one trunk bumped keeps its new line, and the bump is
decided as before. A removed version line is still refused.

## 2026-11-12 10:32 — Steps that need Docker say so

A step in `.wt-sync.yaml` can declare `needs: [docker]`. A run probes Docker
once before anything moves and refuses the worktrees whose steps need it when
it does not answer; `--allow-owed` rebases anyway and owes the step.
`wt sync doctor` now checks Docker only for a step that declares it: add
`needs: [docker]` to the steps that need it.

## 2026-11-12 10:31 — A check after every replayed commit

`each_commit:` in `.wt-sync.yaml` runs a step at every replayed commit that
touches its paths, so each commit of a stack still builds. One that fails
stops the rebase at that commit; amend the fix in and `wt sync resume` checks
it again. `wt sync` says how many commits a run would check, and
`docs/sync-declaration.md` describes every key of the file.

## 2026-11-12 10:12 — A version rule that keeps the kind of each bump

`rule: shift-bump` in `.wt-sync.yaml`, for `owned-line` and `openapi`,
makes each pick's bump again on top of trunk: a minor stays a minor, a
patch a patch. A stack that bumped 2.46.0 → 2.47.0 → … → 2.49.3 lands
on 2.48.0 … 2.50.3 after trunk took 2.47.0. `max-plus-patch` is unchanged.

## 2026-11-08 22:53 — Safer Time Machine exclusions

The main checkout stays backed up through path aliases and nested `wt setup`
runs. A failing tmutil warns once and is not retried; a worktree left by a
failing checkout hook is still excluded. Restore warns if it cannot load
the worktree's configuration for its integrations.

`wt config set timemachine false` stops future exclusions. Folders already
excluded stay excluded; run `tmutil removeexclusion <folder>` to back them
up again.

## 2026-11-08 19:50 — Read resolved configuration as JSON

`wt config --json` prints the resolved repository configuration for tools,
including developer config files and directories, the main checkout, and your
branch naming overrides. `wt schema config` prints its versioned schema.

## 2026-11-07 10:40 — Worktree folders stay out of Time Machine on macOS

`wt new`, `checkout`, `pr checkout`, `adopt`, `setup`, `migrate` and
`restore` now exclude the `<repo>_wt` folder (or a worktree elsewhere by
itself) from Time Machine; the main checkout never. `wt config set
timemachine false` stops future exclusions, and `wt doctor` shows the state.
Folders already excluded stay excluded until you run
`tmutil removeexclusion <folder>`.

## 2026-10-29 08:22 — `wt up --json` says when your user file or GitHub is not working

`wt up --json` ran in silence when the user config could not be read or
GitHub did not answer. It now prints the same `wt:` warning on stderr as
every other command; stdout still carries the one object alone.

## 2026-10-29 07:55 — `wt session send` says `notExact` for a name that is not exact

A worktree pattern that only matched, without `--expect-session`, was
refused with `errorCode` `noSession`, as if nothing matched. It is now
`notExact`, as `wt session stop` says (schema `session-send` 1.1.0).

## 2026-10-29 06:50 — `wt remove` says when your user file or GitHub is not working

A plain `wt remove` ran in silence when the user config could not be read or
GitHub did not answer. It now prints the same `wt:` warning on stderr as
every other command.

## 2026-10-29 06:37 — Ctrl-C during `wt sync --rebase --all` says how to put the worktree back

Interrupting a bulk rebase could exit with a bare "interrupted" before the
way back for the worktree caught mid-rebase was printed. Now the rebase in
flight is the one that answers the signal, every time.

## 2026-10-29 06:19 — `wt refs purge` and `wt refs restore` tokens cover more

A `wt refs purge` token now covers what the purge would lose, and a
`wt refs restore` token covers origin's URL when a remote ref can go back
to it. An older wt's token for a purge that loses commits, or for a restore
that puts a remote ref back, is refused as a changed plan: read the plan
again.

## 2026-10-29 00:02 — "2 pushes to retry", not "pushs"

A `wt sync keep` pass that finds trunk unchanged and has more than one push
to retry now says "2 pushes to retry".

## 2026-10-28 23:31 — help and `wt about` wrap wide characters by the columns they take

Help and `wt about` now measure text in terminal columns. A Chinese,
Japanese or Korean character or an emoji takes two, so a wrapped line no
longer runs past the terminal's edge. A table row whose cell follows å, ä or
ö no longer hangs its wrapped lines too far to the right.

## 2026-10-28 23:05 — `wt remove --help` says merged branches can come back

The help no longer says a merged branch is deleted: it is moved into a pin
under `refs/wt-swept/<run>/`, and `wt refs restore <run>` puts it back until
`wt refs purge`.

## 2026-10-28 22:20 — a git that fails stops wt instead of reading as "not there"

When git fails or times out while wt reads a branch, origin's HEAD or a
reflog, wt now stops and says what git said, where before it could carry on
as if the branch were gone: `wt remove` leaves the branch alone, `wt sweep`
and `wt sync` refuse, and `wt restore` reports a repository problem.

## 2026-10-22 10:17 — coloured help and status words

In a terminal, `wt --help` shows bold headings, cyan command names, green flag
names and dim notes, `wt doctor` marks its lines green and yellow, and an error
starts with a red `wt:`. Nothing is coloured in a pipe, under an agent or a CI
runner, with `NO_COLOR` set or `TERM=dumb`; `--color=always` forces it for one
call and `--color=never` turns it off.

## 2026-10-22 10:14 — three old flag spellings go, and install.sh is simpler

`wt remove --me`, `--skip-build` and `wt repos --doctor` are gone; use
`wt remove .`, `--no-build` and `wt doctor --all`. `install.sh` no longer keeps
a record of what it installed: it overwrites and removes only files that are
recognisably wt's own, and still refuses to touch anything else.

## 2026-10-22 10:10 — help follows your terminal's width

Help and `wt about` wrap to the width of the terminal, up to 180 columns, and
keep the flag list and the command list in aligned columns. Piped, they are not
wrapped: each paragraph and each description is one line.

## 2026-10-19 12:32 — Release locally when Actions minutes run out

Run scripts/release-local.sh on a pushed tag to build and publish through
the existing workflow with act. Preview with --plan, or build without
publishing with --dry-run.

## 2026-10-18 13:36 — wt shell, and releases you can install with mise

- `eval "$(wt shell)"` in your shell rc loads the shell layer from the binary
  itself, so it always matches the wt you run. `wt shell --compat` prints
  worktree_functions.sh. The old `source ~/.local/share/wt/wt.sh` still works.
- A `v*` tag now publishes darwin and linux binaries, stamped like a local
  build, so `mise use -g github:anlindstrom/wt` installs wt.

## 2026-10-16 15:17 — wt port: a dev-server port per worktree

- `wt port [<work>]` prints a port of the worktree's own, 10000–19999, hashed
  from the repository and the branch, so it is the same every time.
  provision.sh and the build command get it as `WT_PORT`, with `WT_BRANCH`
  and `WT_WORK`. Nothing is reserved; `devports` says whether it is free.

## 2026-10-16 15:16 — build caches cloned into new worktrees

- `WORKTREE_CACHE_DIRS=(node_modules .gradle)` in worktree.conf has
  `wt new`, `checkout`, `pr checkout`, `adopt` and `setup` clone those
  gitignored caches from the source checkout (the main one by default)
  copy-on-write, before provision.sh and the build. Where the disk cannot
  clone they are skipped, never copied. `--no-cache` skips them; `--json`
  names the step `cache` (`new` 1.1.0, `checkout` 1.2.0).

## 2026-10-16 15:08 — --reap stops what still runs in a worktree

- `wt remove` names the dev servers and watchers still running in a
  worktree; `--reap` stops them first (SIGTERM, SIGKILL after 5s), but not
  agents, other users' or terminal processes. `remove`, `remove-plan` 1.5.0.
- `wt sweep` keeps a merged worktree something still runs in; `wt sweep
  --reap` stops those processes and removes it. `sweep-plan` 1.6.0,
  `sweep` 1.5.0.

## 2026-10-16 15:04 — wt list and wt status mark a pull request's checks

- The PR column marks what the checks on each pull request's last commit say,
  after its number: `#87 ✓ open` passing, `✗` failing, `●` running, nothing
  when it has none. Asked in the same call and cached with the pull request;
  `wt status <work>` shows it on its pr line. JSON output is unchanged.
- `wt pr list` counts a cancelled check as failing, as GitHub's own summary
  of the checks does, so it and the mark agree.

## 2026-10-16 08:20 — wt session stop

- `wt session stop <work> [<session>]` stops one background Claude session
  with `claude stop`; its conversation is kept and `claude attach` resumes it.
  A session open in a terminal and a Codex session are refused, a parked one
  is reported as already stopped, and it never stops a guess among several.
  `--dry-run` stops nothing; `--json` is `session-stop` 1.0.0.

## 2026-10-15 06:20 — wt session list and wt session send

- `wt session list` shows a worktree's agent sessions, their state, last
  activity and inbox; with `--all` every repository's, from one claude call.
- `wt session send <work> [<session>]` writes stdin to one running Claude
  session. It never guesses among several, never sends to a parked one, and
  caps the message at 256 KiB. `--json` for both, 1.0.0.

## 2026-10-14 23:26 — wt sync fails a lone bump trunk took, on git 2.56 too

- A version-bump commit trunk already has, at a number wt cannot lift, makes
  the sync fail and restore the branch again under git 2.56. Before this it
  stopped and handed a person a pick that had nothing to fix.

## 2026-10-14 22:26 — wt status says a branch trunk already has needs no rebase

- `wt status --json` (1.9.0) reports `upIneligibleCode` `alreadyOnTrunk` for a
  branch with no commit its trunk lacks, so tools stop offering a rebase for
  it. A remote branch that is gone changes nothing.

## 2026-10-14 20:31 — interrupted installs recover; flag conflicts exit 2

- An interrupted install can be retried or uninstalled: ownership covers both
  the old files and the pending upgrade, with each file replaced atomically.
- Mutually exclusive flag combinations exit 2 and show usage.
- Three older what's-new headings are restored to their original meanings.

## 2026-10-14 19:53 — install.sh upgrades proven legacy installs

- An older wt binary is adopted when Go's build metadata names wt's command.
  The two shell files in share/wt are adopted too, and ownership is recorded.
- Adoption is reported on stderr. Foreign binaries and symlinks are refused.

## 2026-10-14 19:40 — consistent CLI exits, version and safe installs

- Usage mistakes exit 2; unavailable launchd exits 3. SIGINT exits 130
  and SIGTERM exits 143, after stopping what wt started.
- wt --version prints the same bare line as wt version. Help wins over
  invalid flags before --; remove help links to docs/remove.md for details.
- install.sh refuses foreign files; --uninstall removes its unchanged files.
  What's-new entries fit in 80 columns and stay newest first.

## 2026-10-13 09:59 — a parked background session no longer blocks wt up

- A background session waiting on you with no process running counted as
  busy for as long as it sat there, so `wt up` refused its worktree. It is
  idle now: `wt up` and `wt sync` name it and go ahead, `wt remove` and
  `wt sweep` still keep its worktree. One with a process stays busy.
- A background session opened in a terminal is listed twice by claude, and wt
  counted the second row as another session, so it refused itself. It is one.

## 2026-10-13 06:19 — wt cd takes the name tab completion gives it

- `wt cd <tab>` offers `feat/login-crash`, and `wt cd feat/login-crash` then
  said "no worktree matches": the branch is `feat_wt/login-crash`, so the
  completed name matched nothing. `wt cd`, `wt exec`, `wt attach` and `wt find`
  now take `<type>/<work>`, whole or the start of it.

## 2026-10-10 11:11 — old sync and quarantine spellings are gone

- Type `wt sync rebase` for `wt sync run`, `--rebase` for `wt sync --run`,
  `--move-to <dir>` for `--quarantine <dir>` and `wt purge <dir>` for
  `wt quarantine purge <dir>`. The old ones were kept for an older gittree.
- `--run` and `--quarantine` are now unknown flags and `wt quarantine` an
  unknown command. `wt sync run` now means the worktree named run: it never
  rebases, and with a name after it fails with "accepts at most 1 arg(s)".

## 2026-10-10 01:27 — a renamed branch is pushed where its pull request is

- wt pushed every branch to `origin/<its own name>`: a branch wt had renamed
  got a second remote branch and a stale pull request. A rename by wt now
  records where the branch pushed; `wt sync push-to` records or shows it.
- A branch tracking another name with nothing recorded is asked about once;
  unattended it is rebased and not pushed.
- Changed: `wt new` sets no upstream; a same-named upstream on another remote
  is pushed there; `--json` gains `noPushReason` and `fixCommand`.

## 2026-10-09 13:59 — wt list shows Claude sessions, and wt attach opens one

- `wt list` has a `SESSION` column when a worktree has a Claude Code session
  in it and every row still fits the terminal: its name, its state (`needs
  input`, `working`, `done`, `idle in a terminal`) and `+N` for more.
  `wt list --wide` shows it whatever the width; `--no-sessions` leaves it out.
- `wt attach <pattern>` opens that session and asks which when there are
  several; `wt attach <id>` picks one outright; `wt attach <pattern> --resume`
  continues the worktree's last conversation. Source `wt.sh` again first.

## 2026-10-08 12:05 — --move-to and wt purge replace quarantine

- `wt remove <work> --move-to <dir>` and `wt sweep --move-to <dir>` move a
  worktree into a folder; `wt restore <dir>` puts it back, `wt purge <dir>`
  deletes it for good. They were `--quarantine` and `wt quarantine purge`.
- Help and messages say "a removed worktree" and "its folder". Nothing on disk
  or in `--json` is renamed: folders made before restore and purge as before.
- For tools: `wt schema remove` at 1.4.2 or later has the new spellings.

## 2026-10-08 11:25 — wt inside Claude Code

- `mods/wt` is a Claude Code mod. Above the prompt, one line says the worktree
  you are in, in git's marks: `/wt · login ↓4↑2 main`. `/wt` opens a small
  dialog: `u` runs wt up, `p` puts the push in your prompt, `z` undoes.
- Options, off until set: `gittree` (**gittree ↗** on that line) and
  `reviewStatus` (your last input and last review, once they are old).
- Install: `claude plugin marketplace add <this checkout>`, then
  `claude plugin install wt@wt`. The README has the rest.

## 2026-10-08 11:10 — the sync plan lists the deferred steps a run may perform

- For tools: `wt sync --json` on each worktree, and `wt status --json` on each
  stack member, list the steps `.wt-sync.yaml` on trunk declares under `defer:`,
  as `deferredDeclared` (sync 1.4.0, status 1.7.0).
- Declared, not predicted: a step with `paths` runs only when the rebase
  changes one of them, which nothing knows before the rebase.

## 2026-10-08 11:03 — wt sync run is now wt sync rebase

- Sync is the workflow: fetch, simulate, safety ref, strategies, deferred steps,
  push, undo. Rebase is the method, so the verb says it: `wt sync rebase
  <work>...`, and `wt sync <work> --rebase` at the end of a line.
- `wt up` says what it is: the short form of `wt sync rebase . --if-ready`.
- Nothing a repository carries changes: `.wt-sync.yaml`, plan and state files,
  config keys, `wt sync`, `resume`, `undo`, `doctor` and `keep` are as they
  were.
- JSON: the result's `command` is `sync rebase` (sync-run 1.3.0).

## 2026-10-06 21:43 — wt no longer calls a running Superset stopped

- Superset 1.36.0's `superset status` calls a host service stale while it is
  serving. wt took that for "not running": `wt new` skipped the registration
  and `wt doctor` said to start an app that was already up.
- wt now asks the host itself when status says stale. If it answers, worktrees
  are registered and removed as before, and `wt doctor` says the host is up
  and the stale manifest is Superset's bug. If not: "start the Superset app".
- `wt doctor` says when Superset has fixed it and the workaround can go.

## 2026-10-06 17:16 — wt up checks a branch against its own remote

- `wt up` and `wt sync run` check each branch against its own remote, fetched
  with trunk. Behind it: fast-forwarded, then rebased if anything is left to.
- Diverged from it, with commits there the branch never had: refused, unless
  `--allow-diverged`. Rebased and not pushed yet runs again.
- JSON: `ownRemote` (status 1.6.0, sync 1.3.0), `ownRemoteSync` and the
  result `fastForwarded` (up 1.4.0, sync-run 1.2.0).

## 2026-10-02 13:40 — wt sees Codex sessions

- A Codex session in a worktree now counts like a Claude one: `wt up`,
  `wt sync`, `wt remove`, `wt sweep` and the local-trunk fast-forward refuse
  under a busy one, and `wt list`, `wt status` and the plans name it.
- `codex exec` is always busy. An interactive `codex` is idle once its last
  turn has finished. A thread the Codex app runs counts while its turn is open.
- JSON: sessions carry `kind` `claude` or `codex`: status 1.5.0, sync 1.2.0,
  remove-plan 1.4.0 (new required `kind`), remove 1.4.1.

## 2026-10-01 06:55 — wt pr checkout says what went wrong, and what to do

- A local branch that has diverged from an open pull request is refused before
  anything is made: how far ahead and behind it is, and the `git branch -m`
  or `git branch -D` that moves it out of the way. wt never does either.
- A gh that fails is reported by git's own `fatal:` line, not the first
  notice above it, and the error says the half-made worktree was removed.

## 2026-09-30 13:18 — wt sweep and wt remove pin the branches they delete

- A branch `wt sweep` or `wt remove` deletes is moved into refs/wt-swept/,
  one run per sweep or removal: `wt refs restore <run>` puts it back,
  `wt refs purge` deletes it for good. --quarantine still pins its own way.
- JSON: sweep 1.4.0 and remove 1.4.0 (`runId`, `pin`, restoreCommand via
  wt refs restore).

## 2026-09-30 13:17 — wt sweep's JSON plan shows its config fingerprint

- `wt sweep --dry-run --json` has `configFingerprint`, the SHA-256 of the
  configuration file its token covers, so two plans can be compared.
  JSON: sweep-plan 1.5.0.

## 2026-09-30 09:28 — wt refs sweeps backup branches and tags aside

- `wt refs sweep` moves backup/*, safe-* and similar refs that another ref
  contains, or older than 14 days, to pins you can restore.
- `wt refs swept` lists runs, `restore` puts one back, `purge` deletes.
- Patterns and age: `ref_sweep_patterns`, `ref_sweep_age` in `wt config`.
  JSON: refs-sweep, refs-restore, refs-purge (+ -plan), refs-swept 1.0.0.

## 2026-09-28 16:37 — Trunk is development, main or master, never a guess

- Without MAIN_BRANCH, trunk is origin/HEAD, else the first of development,
  main and master that exists here or on origin. trunk and develop are gone.
- When none exists, commands stop with "cannot tell which branch is trunk";
  `wt init --yes` refuses and `wt init` asks you to name it.
- --json never says currentBranchGuess any more; such a repo is noConfiguration.

## 2026-09-28 16:29 — wt remove --json says how trunk was found

- The remove plan and result carry `trunkSource`, as the other plans do,
  and the plan's token covers it. JSON: remove-plan, remove 1.3.0.

## 2026-09-28 15:52 — Trunk is no longer the branch the main checkout is on

- Without MAIN_BRANCH, trunk is origin/HEAD, else main, master, trunk,
  development or develop (on origin first), and only then the checked-out
  branch — which `wt config` and `wt doctor` now call a guess, and `wt init`
  says it pins. A clone without origin/HEAD used to take its feature branch.
- `--json` says how: `trunkSource` in status, up, sync, sweep's plan and the
  new/checkout plans — `currentBranchGuess` means do not trust trunk.

## 2026-09-28 15:25 — wt works in a repository nobody ran `wt init` in

- With no bin/worktree config, every command runs on what `wt init --yes`
  would write (trunk from origin, feat_wt, no build), held in memory, so the
  Claude Code worktree hooks work in any clone. `wt new` says so in one
  stderr line; `wt config` and `wt doctor` show the values as detected.
- `wt init` still pins them. JSON: `configured` false now means detected.

## 2026-09-28 13:44 — A killed wt no longer leaves provisioning running

- SIGKILL to wt, or to the group it runs in, used to leave provision.sh, a
  build or a writing git running in the new worktree. A small `wt reaper`
  now stops them when wt goes. Read-only commands never start one.
- docs/json.md: "Signals and what wt starts".

## 2026-09-28 13:38 — wt remove --force=<list> goes past only what it names

- `--force=idle-sessions,hidden-files` (also `busy-sessions`, which covers
  idle ones, `sessions-unknown`, `lock`); bare `--force` is all, as before.
  `--force=` is none; `--force=true` and `--force=false` are usage errors.
- The sessions are read again right before the checkout goes: one that
  turned busy or arrived since refuses unless `--force` names its state.
- JSON: `forceWith` on the plan and each problem, `forced` on the result;
  the token covers each session's state. remove-plan, remove 1.2.0.

## 2026-09-28 13:32 — wt quarantine purge deletes a quarantine for good

- `wt quarantine purge <dir>` deletes the pins under refs/wt-quarantine/ and
  the folder, after saying what goes and which commits become unreachable.
  It refuses anything that is not a settled wt quarantine, deletes only
  inside the folder it checked, and a purge stopped anywhere is finished by
  running it again; no wt restore takes one being purged.
- JSON: quarantine-purge-plan, quarantine-purge 1.0.0; recovery 1.2.0.

## 2026-09-28 13:21 — wt checkout takes a branch that is only on a remote

- `wt checkout origin/topic`, or a bare `wt checkout topic` when no local
  branch has the name and one remote does, creates the local branch at the
  remote-tracking commit, tracking it, then the worktree. Nothing is
  fetched; several remotes having it is refused unless checkout.defaultRemote.
- JSON: checkout-plan, checkout 1.1.0 (`source`, `remote`, `remoteRef`).

## 2026-09-28 13:20 — wt restore run again finishes a branch's config

- A restore that made a deleted branch again and then failed to write its
  config now owns that branch when run again: the missing entries go back,
  none twice, a value set since is left alone, and it only says restored
  once the config is back. JSON: recovery 1.1.0 (`restore.createdBranch`).

## 2026-09-28 13:18 — --keep-superset leaves the Superset workspace alone

- `wt remove` and `wt sweep --keep-superset` do not ask Superset to delete
  the workspace. Superset's delete removes whatever is at the path it
  recorded, so a tool making worktrees while it removes others passes it.
- JSON: the superset step can say `optedOut`; `keepSuperset` in the plans
  and their tokens. remove-plan, remove 1.1.0; sweep-plan 1.4.0, sweep 1.3.0.

## 2026-09-28 10:16 — wt remove speaks JSON, and holds to its plan

- `wt remove <work> --dry-run --json` prints the plan: HEAD, where the branch
  stands and what becomes of it, every refusal as a code, what would be lost,
  and a token. `--yes --json --expect <token>` removes only that plan and
  prints one result, effect by effect, even when interrupted.
- JSON: remove-plan, remove 1.0.0.

## 2026-09-28 08:52 — Removing a worktree removes its Superset workspace

- With `wt config set superset true`, `wt remove` and `wt sweep` (plain or
  `--quarantine`) delete the worktree's Superset workspace once its directory
  is gone and git no longer lists it; Superset down is one line, never a
  failure. `wt restore` registers it again, like `wt new`.
- JSON: sweep 1.2.0, `superset` on each item.

## 2026-09-28 01:18 — Remove moves a worktree aside instead of deleting it

- `wt remove <work> --quarantine <dir>` and `wt sweep --quarantine <dir>` move
  the checkout and its `.git/worktrees/<id>` into a new folder, renames only,
  journalled step by step in `<dir>/recovery.json`. `wt restore <dir>` puts
  it back, branch and config included. A branch step that fails after the
  folder has gone now says "partly done". JSON: recovery, restore(-plan)
  1.0.0; sweep 1.1.0, sweep-plan 1.2.0.

## 2026-09-28 00:46 — Keepers for many repositories at once

- `wt sync keep start --all` (or `--roots`, `--profile`) installs one keeper
  per repository with a `.wt-sync.yaml` on trunk, asked once (`--yes`,
  `--dry-run`); ones already kept are left as they are, the rest are skipped.
- `wt sync keep stop` and `wt sync keep status` take the same selection.

## 2026-09-27 23:55 — wt up and wt sync run bring local trunk along

- After fetching, `wt up`, `wt sync run`/`--run` and the keeper fast-forward
  local trunk to origin when safe: checked out nowhere, or in a clean checkout
  with nothing in progress and no busy session. Otherwise one line says why.
- `--no-ff-trunk` or `wt config set ff_trunk false` turns it off.
- JSON: `trunkSync` in up (1.2.0), sync-run (1.1.0) and status (1.2.0).

## 2026-09-27 23:44 — Help fits in 80 columns

- Every line `--help` prints now fits an 80-column terminal: flag descriptions
  wrap under themselves, and the `wt sync` flow table and the settings list
  are rewrapped. A test holds every command to it, hidden ones included.
- `wt branch-strip --help` shows examples.
- `wt config` says `main checkout:` where it said `main root:`.

## 2026-09-27 23:36 — wt remove refuses what it could not see

- `wt remove`, `wt sweep` and the Claude hook now refuse a worktree with work in
  a submodule (whatever git's config says), an unreadable status, an operation
  in progress, commits only its HEAD or its submodules hold, or a worktree
  inside it.
- Any Claude session in it, or a listing that failed, refuses remove, migrate
  and sweep alike; the session running wt does not count. `--force` goes past
  that.

## 2026-09-27 23:10 — JSON results for wt sync run, resume and undo

- `--json` on `wt sync run`, `wt sync --run`, `resume` and `undo` prints one
  result object on stdout, progress on stderr: per worktree what it came to,
  its safety ref, deferred steps and the command that undoes it.
- `--expect <token>` from `wt sync --json` refuses a run whose overview changed.
- `wt schema sync-run` prints its JSON Schema (1.0.0).

## 2026-09-27 22:51 — wt new and wt checkout for tools

- `--dry-run` says what `wt new` / `wt checkout` would create, or why not.
- `--dry-run --json` is that plan with a token; `--json --expect <token>`
  creates only if the base (or the branch, for checkout) has not moved since.
- `--json` reports each side effect: worktree, branch, config, provision,
  submodules, build, Superset. `wt schema new` prints the schema.

## 2026-09-27 22:45 — wt sync --json, the overview for tools

- `wt sync --json` prints the overview as one object: every worktree with its
  group (ready, needs you, skipped, current), class, stack, stops and the
  strategies that resolve them, plus a token naming what a run would start on.
- With `--all`, `--roots` or `--profile` it is an array, one per repository.
- `wt schema sync` prints its JSON Schema (1.0.0); docs/json.md explains it.

## 2026-09-27 22:43 — JSON for wt sweep

- `wt sweep --dry-run --json` is the plan as one object: every row, why it is
  merged (ancestor, patch, pull request) or kept (dirty, session, lock…), and a
  token. `wt sweep --yes --json --expect <token>` sweeps only that plan.
- A worktree whose `git status` fails is now kept rather than removed, and
  each worktree is checked again right before it goes, not once for all.

## 2026-09-27 22:34 — wt status shows pull requests, with --no-pr and --refresh

- `wt status` has `wt list`'s PR column, from the same five-minute cache.
- `wt status` and `wt status <work>` take `--refresh` to ask GitHub again and
  `--no-pr` to ask it nothing, as `wt list` does.

## 2026-09-27 22:33 — whitespace no longer counts as the same change

- `wt remove` and `wt sweep` delete a branch whose commits are all on trunk
  under new ids only when each patch matches byte for byte. git cherry ignores
  whitespace, so a change trunk has only with other indentation used to count
  as landed; that branch is now kept.

## 2026-09-25 16:25 — JSON Schemas for the --json output

- `wt schema` lists the JSON Schemas of `wt status --json` and `wt up --json`;
  `wt schema up` prints one, for validating output or generating types.
- They are built into the binary and published under `schema/` in the repo.
- Each output now says its `schemaVersion` (1.1.0): minor for an added field or
  value, a new major for anything that breaks a reader.

## 2026-09-25 16:00 — JSON for tools driving wt

- `wt status <work> --json` is the plan for `wt up`: trunk, eligibility, the
  stack it would move, sessions, and a token. It writes nothing.
- `wt up --json` prints one result object; `--expect <token>` refuses the run
  if the plan changed. The schema is `docs/json.md`.

## 2026-09-25 14:28 — --yes pushes

- `-y` is yes to every question, the push included: `wt up -f -y` rebases and
  pushes. `--no-push` keeps the push out; without `-y` the push is still asked,
  and Enter still means no. The same for `wt sync run` and `wt sync resume`.

## 2026-09-24 21:48 — --force past a Claude session

- `wt up -f` and `wt sync run <work> -f` rebase even with a Claude session busy
  in the worktree: the session is named, and told at the finish.
- It lifts nothing else: uncommitted changes and a conflict that is yours
  still refuse, and a run with nothing named does not take it.

## 2026-09-24 15:05 — wt up: onto trunk, if it is clean

- `wt up` rebases the worktree you are in onto trunk only when nothing would be
  handed to you; otherwise it touches nothing, says why and fails.
- It is `wt sync . --run --if-ready`, and also works where trunk has no
  `.wt-sync.yaml` (conflict-free only there). `--push` pushes without asking.

## 2026-09-24 13:13 — One way to say things, and safer defaults

- With no terminal, `wt sync --run` with nothing named, or across repositories,
  rebases nothing without `--yes`.
- The push question defaults to no; `--yes` asks nothing and pushes only with
  `--push`.
- Renamed: sync class clean → conflict-free, `keep run` → `keep once`,
  `--skip-build` → `--no-build` (the old names still work); `wt setup
  [<from-dir>]`.
- New: `--dry-run` on sweep and remove; `--all` on doctor, list and status; `-f`
  for every `--force`. `wt repos --doctor` is now `wt doctor --all`.

## 2026-09-24 10:59 — Your roots, and wt across every repository

- `wt config set root.work ~/src/work` names a folder of repositories, or one
  repository such as `~/dotfiles`; `profile.<name>` names a hand-picked set.
- `wt repos` lists them, with whether wt sync is set up (`--doctor` for more).
- `wt sweep --all` and `wt sync --all [--run]` act on every one, asked once.
- `wt sync . --run --if-ready` rebases only if nothing needs you, else fails.

## 2026-09-24 09:25 — A branch GitHub rebased and merged is merged

- `wt remove` and `wt sweep` now delete a branch whose every commit is on trunk
  under a new id, which is what "rebase and merge" on GitHub leaves locally.
  Before, it read as "not merged: 11 commits ahead" and was kept.
- When something else removes a worktree while `wt remove` is asking, it now
  says so and what became of the branch, instead of "run the command again".

## 2026-09-21 18:05 — Your branches, named the way you name branches

- `WORKTREE_BRANCH_SUFFIX=""`, or `wt config set branch_suffix ""`, names
  branches `fix/login-crash` instead of `fix_wt/login-crash`.
- `WORKTREE_TYPE_NAMES=(feat=feature)`, or `wt config set type_names
  "feat=feature"`, calls a type what you call it: branch `feature/login`.
- Nothing moves on disk, and both spellings name the same work: the worktrees
  stay under `<repo>_wt/<type>_wt/<work>`, which is wt's layout.
- The repository wins where it named one; otherwise you do, everywhere.

## 2026-09-19 14:40 — pull requests found by branch; remove knows what landed

- wt asks GitHub about the branches its worktrees are on, by name, not the 50
  most recent pull requests: an open one of any age shows again.
- One cache per repository, a fact per branch, shared by list, status, pr open
  and sweep; a new branch does not wait, and a cached column says how old it is.
- `wt remove` now deletes a squash-merged branch too, from that cache alone —
  no gh, no network. Only for one merged into **trunk**: a stacked pull request
  merged into its parent has landed nothing, and is left alone everywhere.

## 2026-09-19 09:26 — Sweep knows what merged, and settings fail closed

- `wt sweep` now sweeps a worktree whose pull request GitHub merged even when
  git cannot see it — a squash or rebase merge — if the branch is still at the
  commit it carried, and every row names its pull request.
- The `wt list` PR column is cached five minutes; `--refresh` asks again, and
  `wt pr open` opens one in the browser. A gh call that failed is one line.
- A settings file wt cannot parse turns every integration off for that run and
  says so; one bad key in a file that parses keeps the rest.

## 2026-09-19 08:07 — wt pr checkout: a worktree for a pull request

- `wt pr checkout 12` makes a worktree for that pull request and provisions it
  like any other; with no number it lists the open ones and you pick. It goes
  on the pull request's own head branch, set up by `gh pr checkout` inside it,
  so a push updates the pull request — forks included.
- `wt pr list` is the same from the other end; `wt list` grows a `PR` column
  and `wt status <work>` a pull request line, both from one bounded `gh` call.
  On by default; off with `wt config set github false`.

## 2026-09-19 07:26 — Your own settings, and Superset is now opt-in

- `wt config set superset true` turns the Superset registration on; it is off
  until you do. Your settings live in `~/.config/wt/config.toml` (or under
  `$XDG_CONFIG_HOME`), which does not have to exist, and `github`, on by
  default, is the second one. Your switch is the master: with superset off wt
  runs no Superset subprocess whatever a repo's `SUPERSET_REGISTER` says.
- `wt config` now prints them with where each value came from; `get`, `set`,
  `unset` and `path` work from anywhere. `--shell` is unchanged.

## 2026-09-19 06:52 — wt new registers the worktree with Superset

- `wt new` and `wt checkout` hand the worktree to the Superset app, which
  adopts the checkout git already has. Off until `wt config set superset true`,
  and then only when the app is running and this repo is one of its projects;
  a repo Superset does not track passes in silence, anything that was set up
  and failed is one line on stderr, and stdout and the exit code never change.
- `SUPERSET_REGISTER=auto|on|off`, or `--no-superset` once; `wt doctor` has a
  Superset section. Nothing is deregistered: `superset ws delete` takes the
  checkout off disk, so that stays a thing you do in Superset.

## 2026-09-17 16:58 — wt sync keep rebases the ready worktrees on a timer

- `wt sync keep start` installs a launchd job that runs `wt sync keep run`
  every 30 minutes: fetch trunk, and when it moved, rebase every worktree the
  table calls ready and push with the lease. A worktree with any session in
  it, idle or busy, is left alone: nobody is there to ask.
- Every pass is logged to `.git/wt-sync-keep.log`; `wt sync` says `kept at
  14:20, next 14:50`, `wt sync keep status` says what the last pass did, and
  `wt sync doctor` has a `keeper` row. `wt sync keep stop` removes the job.

## 2026-09-17 15:41 — Clearer answers at the edges: sweep, new, status, cd, sync

- `wt sweep` lists a worktree left detached at a merged tip under kept, with the
  `wt remove <path>` that takes it.
- `wt new .` and `wt new /` are refused with what they name; a bare `wt cd`
  outside every repository says `not inside a git repository`.
- `wt status` and `wt sync --no-fetch` say `as last fetched (when is not
  recorded)` without a fetch age; a `wt sync` row that hit an error reads
  `unknown`.
- Ctrl-C leaves no temp directories, and a running git gets to remove its locks.

## 2026-09-17 15:24 — wt cd and wt exec complete the worktrees

- `wt cd <tab>` and `wt exec <tab>` offer the work names of this repository's
  worktrees, as `wt path` and `wt remove` already did. Pick one, then for
  `wt exec` type the command: from that word on your shell completes as it
  would for any command, so file names work as usual.
- `.` and `/` are not offered: each is one key, quicker to type than to pick.

## 2026-09-16 14:31 — . names this worktree; / names the main checkout

- `.` now names the worktree you are standing in for every command, `wt cd`,
  `wt exec` and `wt find` included: `wt cd .` from a subdirectory takes you to
  that worktree's root, and from the main checkout to its root.
- `/` is the main checkout everywhere: `wt cd /`, `wt find /` and `wt path /`
  go there, `wt branch /` prints trunk, and the commands that act on a worktree
  refuse it as they refuse its path. A bare `wt cd` still goes to the main
  checkout.

## 2026-09-16 12:45 — wt status counts against trunk; . names this worktree

- `wt status` has a TRUNK column: how many commits each branch is behind and
  ahead of origin/<trunk> as last fetched, or the local trunk without it; the
  first line says which. Nothing is fetched.
- `wt status <work>` prints that worktree alone, one fact per line, then the
  verdict `wt sync` would give it, simulated against trunk as last fetched.
- `.` names the worktree you are standing in for every command that names one
  (`wt status .`, `wt sync .`, `wt remove .`).

## 2026-09-16 06:25 — wt sweep removes the worktrees on merged branches too

- A merged branch that a worktree has checked out used to be kept with a
  pointer to `wt remove`. Now the sweep removes the worktree itself, and the
  branch with it, when nothing is using it: nothing uncommitted, no lock whose
  holder is still running, and no agent session in it, idle or busy. The plan
  lists every directory that will go before the one question.
- A worktree that is not safe stays, and its row says why: dirty, the session
  in it, or the pid holding its lock. Everything is read again before it goes.

## 2026-09-15 21:30 — wt sync --run rebases every ready worktree by default

- Look with `wt sync`, then `wt sync --run` (or `wt sync run`) takes every
  worktree the table files under ready: clean or recipe, nothing dirty, no
  session busy in it, no handover waiting. `recipe?` is left out, since its run
  may stop and hand you a plan you did not ask for; so is everything under
  needs you. What is left alone is listed with what holds it.
- It asks before moving even one worktree, since nobody named it; `--yes`
  skips, and `--push` / `--no-push` decide the push up front as before.

## 2026-09-15 09:36 — wt path and wt branch accept any name wt list prints

- `wt path <work>` and `wt branch <work>` now answer for the worktree that
  exists, named by its work name, branch or path, whatever its type. A bare name
  used to take the default type, so `wt path wt-sync-flags` printed a `feat_wt/`
  directory that did not exist while the worktree sat under `docs_wt/`.
- Only when nothing exists does the old reading apply: the default type for a
  bare name, and the path `wt new` would use. A name under two types is refused
  as ambiguous, as `wt remove` refuses it.

## 2026-09-15 09:04 — sync verbs are flags too, for recalled command lines

- `wt sync <work> --run`, `--resume` and `--undo` are `wt sync run`, `resume`
  and `undo`: recall the `wt sync <work>` line you just looked with and add the
  verb at the end instead of inserting it in the middle. A verb's own flags go
  with it (`--yes`, `--push`, `--no-push`, `--force`); given without the verb
  they are refused by name.
- `-y` is now the short form of `--yes` on all three verbs, as on `wt remove`.

## 2026-09-15 07:38 — wt sync lifts versions both sides bumped together

- A branch that bumped `version: 1.2.3` while trunk took 1.2.3 on its own used
  to merge clean, so no rule ran and the branch landed on trunk's number. Now
  `max-plus-patch` runs at that commit too, in the yaml and the spec, and the
  table, plan and run say `owned-line lifted the version to 1.2.4: trunk took
  1.2.3`.
- A line only the branch bumped, or already above trunk, is left alone; a
  version that is not X.Y.Z, or a file whose version lines no longer pair up, is
  refused.

## 2026-09-14 10:27 — wt sync looks at several worktrees at once

- The overview used to simulate one worktree's rebase after another; it now
  runs up to four side by side, so it takes about as long as the slowest
  worktree rather than the sum of them. On a repo with 4 worktrees that is
  1.15 s → 0.8 s, on one with 8 (most current) 0.54 s → 0.39 s.
- The rows and their order are exactly as before, and Ctrl-C during the
  overview now stops every git it started and says `interrupted`.

## 2026-09-13 16:25 — wt sync names the way back and hand-finished rebases

- A handed-over row keeps its stop, subject and file: `at 7/23 "…"  x.ts✗  waits
  on you: wt sync resume, or wt sync undo`; `wt sync <work>` names the plan
  file.
- The needs-you line says resolve, `git add`, then resume, or undo. The plan
  file says `<<<<<<< HEAD` is trunk, lists each never-hand-merge path once, and
  counts `24 merges landed (145 commits)`.
- A handover you finished with `git rebase --continue` is called that by the
  table, `run`, `doctor` and `undo`; `resume` runs what is left.

## 2026-09-13 15:48 — wt sync undo keeps work outside the run

- A rebase you started yourself after aborting the run's is refused, not
  aborted, with or without `--force`; finish or abort it yourself first.
- A commit you made inside the handed-over rebase is named and refused, not
  aborted away. `resume` keeps it; `undo --force` keeps it under a safety ref.
- A forced undo that stops partway no longer leaves a safety ref for a branch it
  never moved, which made every later undo say "already at".

## 2026-09-13 08:28 — worktree.toml rejects misspelled keys too

- A key wt does not read in `worktree.toml` used to pass in silence, so a
  typo like `developer_config_file` quietly did nothing. It is now the same
  error `worktree.conf` gives: `unknown key "developer_config_file"`. A
  retired key gets the same sentence saying what replaced it. The repository's
  own `worktree.toml` and every real `worktree.conf` still load clean.

## 2026-09-13 08:27 — wt about names the commit on a make build too

- A binary from `make build` used to say `wt dev` and nothing about when it
  was built; only `install.sh` stamped the commit and dates. Both now build
  with the same `scripts/ldflags.sh`, so `wt about` reports the commit, the
  build time and the commit time whichever way the binary was made. `dev` is
  still what a build without git says.

## 2026-09-12 03:05 — wt sync sees a dependency-graph overlap it used to miss

- A changed line beginning `-- ` or `++ ` is a change like any other. `wt sync`
  had been skipping those as though they were a diff's `---`/`+++` file
  headers, so an edit to a dependency-graph file could pass as "only the
  version line moved" and the overlap with trunk went unsaid. It now reads the
  hunks properly. Expect a worktree or two to start reporting that both sides
  changed the graph — it was always true, and it is worth your eye.

## 2026-09-12 02:18 — wt sync run reports unfinished work after a push fails

- A run that pushed a branch and then could not read its new tip stopped
  there, and the report it had been building — everything refused, restored,
  failed or left needing you — was never printed. That push is now named as
  one more thing that did not come off, and the run finishes its report.

## 2026-09-11 22:56 — wt sync bounds git calls and explains interrupts

- `git merge-file`, the `git archive` and `tar` behind a conflict script, and
  `wt sync doctor`'s trunk lookups get the same deadline as every other git in
  `wt sync`. One that runs out says it timed out, not that a script is missing
  or trunk does not resolve.
- Ctrl-C while `wt sync run` or `resume` writes the plan names the worktree and
  what puts it back, instead of only `interrupted`. A plan `resume` cannot write
  says the worktree is left mid-rebase and `git rebase --abort` puts it back.

## 2026-09-11 22:34 — wt sweep fits the terminal

- On a terminal, `wt sweep` cuts long commit subjects so each row of its plan
  fits the width, as `wt list` and `wt status` do. Piped, they stay whole.

## 2026-09-11 22:29 — wt sweep says what holds a merged branch

- A merged branch held by a bisect or rebase is listed as `held by the rebase
  in <path>; finish or abort it there`, not sent to `wt remove`, which would
  find nothing to remove. A plain checkout's line says `wt remove` deletes it.
- A branch kept at the last moment says why: it moved, was checked out, or
  trunk no longer contains it.

## 2026-09-11 22:23 — wt remove deletes a branch merged on origin

- Behaviour change: `wt remove` now deletes a branch that `origin/main`
  contains, as last fetched, instead of renaming it and leaving it behind for
  `wt sweep`. That is what a pull request merged on GitHub looks like while the
  main checkout's `main` is behind.
- It still never fetches, and deletes the branch only at the commit the plan
  showed: a branch that moves in the meantime is kept.

## 2026-09-11 07:40 — wt sync fetches trunk before it looks

- `wt sync` and `wt sync <work>` fetch trunk first, so the header names the
  current `origin/main` and its SHA instead of warning `(not fetched)`. The
  fetch moves only that remote-tracking ref.
- `--no-fetch` skips it and says `as last fetched 3h ago`; a fetch that fails
  says why and shows the overview the same way. `wt sync run --no-fetch` uses
  the same words.

## 2026-09-11 07:21 — wt about shows the last few days

- `wt about` lists the newest 5 what's-new entries, or every entry from the
  last 3 days if that is more, instead of only the newest one.

## 2026-09-10 21:59 — an idle session no longer blocks wt sync

- `wt sync run`, `resume` and `undo` go ahead under an idle Claude session:
  shown as `name (idle)`, asked first (`--yes` skips), and told what moved with
  a `wt: …` line after. A busy one is still refused; several show `name +1`.
- The session running the command does not count against its own worktree.
- `claude agents --json` gets 10 s to answer; a timeout is a refusal.

## 2026-09-10 20:48 — wt sweep deletes merged branches

- `wt sweep`, from the main checkout, deletes the local branches origin's
  trunk or the local trunk already contains, after one question (`--yes`
  skips it; without a terminal nothing is deleted).
- Merged branches a worktree still holds are pointed at `wt remove`; branches
  whose upstream is gone before trunk got their commits are listed and kept.

## 2026-09-10 20:39 — wt sync groups worktrees by what to do

- `wt sync` files each worktree under ready, needs you or skipped, one short
  row each, with the stop, collisions and dependency overlap on lines beneath
  and every long list cut to a count.
- `wt sync <work>` prints one worktree in full: every stop and its files,
  every colliding key, every dependency file, one per line under a heading.

## 2026-09-10 19:03 — sync run reads at a glance, and pushes when done

- `wt sync run` and `wt sync resume` mark each line ✓ ✗ ⏭ ⚠, print the undo
  command instead of the safety ref, and end a run of several worktrees with
  a count and a line for each one that did not finish.
- A worktree that finished with nothing owed is pushed at the end with
  `--force-with-lease --force-if-includes`: asked once on a terminal, and
  Enter pushes. `--push` skips the question; `--no-push` prints the command.

## 2026-09-10 15:57 — an empty worktree is no stack parent

- `wt sync run` no longer takes a worktree with no commits of its own, left on
  an older trunk commit, for the parent of every branch cut after it. It pulled
  unrelated worktrees into one stack, and an agent in it refused them all.

## 2026-09-10 12:44 — setup takes --source

- `wt setup --source <name>` says what ran setup, such as `superset`. Setup
  prints it and does nothing else with it yet, so a workspace's setup step can
  pass it now and later behaviour can key on it without a config change.

## 2026-09-10 10:48 — a contested stop is handed to you, and resume finishes it

- `wt sync run` no longer aborts at a conflict that is yours: it leaves the
  rebase in place, what the strategies resolved staged, and a plan file.
- `wt sync resume <work>` checks your work and finishes the rebase. Anything
  unmerged, or a strategy's file hand-merged, is a refusal that changes nothing.
- `wt sync undo <work>` aborts a handed-over rebase and puts the branch back;
  `wt sync` and `wt sync doctor` both name a worktree waiting on you.

## 2026-09-09 23:12 — recipe means every stop resolves

- `wt sync` now replays the whole rebase in the object store, applying the
  declared strategies at each stop. `recipe` means every stop resolves;
  `contested` names the first stop a person owns, wherever it is.
- The first real run had shown the gap: a branch read recipe on its first stop
  and stopped unclaimed at its seventh.

## 2026-09-09 23:01 — migrate takes any worktree, and can rename it

- `wt migrate <worktree> [<type>/<name>]` takes a work name, a branch or a path
  and puts that worktree where the layout says it belongs. Also `wt move`.
- A destination changes the type, the name or both, renaming the branch to
  match; with none, the branch decides.
- It prints the plan first and says what is in the way when it refuses. A dirty
  checkout is not in the way: git's own move carries the work.

## 2026-09-09 21:51 — Superset's layout, and types read from a name

- Superset's `<repo>_wt/<repo>/<type>_wt/<work>` is now a layout wt endorses:
  `doctor` passes it, `list` marks it `s`, and `setup` provisions it where it
  stands. Only `!` — a layout nothing owns — is still a migrate candidate.
- `wt migrate` warns that Superset's workspace holds the old path before it
  moves, not after.
- A bare work name can carry its type: `wt new fix_dev-123` creates
  `fix_wt/dev-123`. An explicit `<type>/<work>` still wins.

## 2026-09-09 20:57 — wt sync run, undo and doctor

- `wt sync run <work>...` rebases worktrees onto trunk with the strategies the
  repository declares, behind a lock and a safety ref under refs/wt-sync.
- Restores are verified, and a step that cannot finish now is deferred rather
  than half-applied; a stack rebases onto its own rebased parent.
- `wt sync undo <work>` puts the refs back, and refuses to discard later work.
- `wt sync doctor` checks what a run needs. Ctrl-C releases the locks and kills
  the running git step.
