# What's new

Newest first, each heading stamped with the local date and time of the change
(several land per day). `wt about` prints the newest 5 entries, so keep each entry to a few lines a human
would want read out to them; the full story is in git history,
and so are the entries older than the newest 30 or so.

## 2026-12-29 15:56 — wt sweep can leave alone what was used lately

`wt sweep --idle-for 24h` (or 3d, 2w) keeps a merged worktree until nobody has committed, checked out or staged anything there for
that long, and its row says how much is left. It works with `--all`, `--roots`, `--profile`, `--dry-run` and `--json`
(`idleForSeconds`, `lastUsedAt`). `wt sweep --help` says what it does not see.

## 2026-12-29 15:51 — A T3 Code that does not answer keeps the worktree

`wt remove` and `wt sweep` took a worktree whose T3 Code thread they could not ask about for one with no open thread. Now `wt sweep`
keeps it and says so, and `wt remove` refuses; `--force=sessions-unknown` goes past it. A thread T3 no longer knows, or a machine
without T3, still holds nothing.

## 2026-12-27 20:31 — Many branches no longer make wt status --json, wt up and wt sync slow

wt asked git once for every pair of branches that had a worktree, to see which is stacked on which. It now reads that in three git
calls however many branches there are, so a repository with dozens of them answers in seconds where it took minutes or timed out.

## 2026-12-25 00:39 — An open T3 Code thread keeps its worktree

T3 stops the agent of a quiet thread, and `wt remove` and `wt sweep` then saw nobody in its worktree. `wt setup` now notes the thread it
runs in, and both ask T3 about it: an open one counts as an idle session (`--force=idle-sessions` goes past it), a settled one does not.
`wt list --json` has the threads as `t3Threads`.

## 2026-12-25 00:24 — Sessions that T3 Code started are called that

`wt list` says "idle in T3 Code" where it said "in a terminal", and `wt attach` and the refusals of `wt remove` and `wt sweep` name T3 Code too.
`wt session list`, `send` and `stop --json` have `entrypoint`, what started the session as Claude Code spells it.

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
