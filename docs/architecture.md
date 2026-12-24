# Architecture

For a person or an agent about to change wt: how the code is laid out, how the
main commands run through it, what wt writes and where, and which promises
every change keeps. The other docs hold the detail; this one says where things
are and why they sit there.

| For | Read |
|---|---|
| what `--json` prints, field by field | [json.md](json.md) |
| `.wt-sync.yaml`, its keys and how a sync run treats them | [sync-declaration.md](sync-declaration.md) |
| `worktree.conf`, branch names, your own settings | [configuration.md](configuration.md) |
| every check `wt remove` and `wt sweep` make | [remove.md](remove.md) |
| the layout on disk, and the rules for tools building on it | [worktree-conventions.md](worktree-conventions.md) |
| what to run for which change | [testing.md](testing.md) |

## The layers

```
cmd/wt                cobra: commands, flags, help, examples, exit codes
  │
  ▼
internal/commands/*   one package per command family; kit is what they share
  │
  ▼
internal/wtsync, repo, git, config, ...   the domain: no cobra, no flags
```

Dependencies point down only. `cmd/wt` builds the command tree and turns flags
into an options struct; the command package does the work against a
`kit.Context`; the domain packages know nothing of commands. A domain package
never imports `internal/commands`, and `internal/git` imports only the two
packages that clean text it prints, `giturl` and `printable`.
`go list -f '{{.Imports}}' ./internal/<pkg>` shows the edges.

### `cmd/wt`

One file per command (`new.go`, `remove.go`, `up.go`, `sync.go`, ...). Each
`new<Name>Cmd` declares `Use`, `Short`, `Long`, `Example` and the flags, and its
`RunE` calls one function in a command package. `root.go` assembles the tree
(`newRootCmd`), opens the context (`openContext`, `withContext`, `openLenient`)
and maps an error to the exit code (`Execute`, `errorStatus`). `width.go`,
`colour.go` and `tty.go` are help wrapping, colour and the prompts. The help
text lives here and nowhere else.

`wt cd`, `wt exec` and `wt attach` start in the shell, since a binary cannot
change its caller's directory. `wt shell` prints `shell/wt.sh` (embedded by
`shell/embed.go`), which defines a `wt` function: `cd` and `exec` resolve the
pattern with `wt find --for-shell` and act in the shell, `attach` asks
`wt attach --for-shell` what to run, and every other command goes to the
binary unchanged (`command wt "$@"`), and so to cobra. A pattern that is a
pull request number is resolved by `kit.Find` through `findPR`
(`internal/commands/kit/find_pr.go`), within the current repository only.

### The context

`kit.Open` (through `openContext`) builds the `kit.Context` a command runs in:

- **`Repo.Root` and `Repo.MainRoot`** (`internal/repo/repo.go`). `Root` is the
  worktree you stand in; `MainRoot` is the main checkout, where branch and
  worktree operations run and where the common git dir is. The two are the
  same in the main checkout.
- **The repository's configuration** (`kit.loadFor`, `config.Load`): the
  first checkout that has one, `Root` then `MainRoot`, and in it
  `worktree.toml` before `worktree.conf` (so a `worktree.toml` in `Root` wins
  over the main checkout's `worktree.conf`, and next to a `worktree.toml` a
  `worktree.conf` is not read); with neither anywhere, detected defaults
  (`Config.Detected`). A branch that changes its configuration file is
  honoured where it is checked out.
- **Your own settings** (`config.User`, `~/.config/wt/config.toml`) decide
  the integrations; a repository cannot switch one on, only decline (its
  `SUPERSET_REGISTER=off`). For branch names the order is the repository's
  file where it set the key, then yours, then the default
  (`Config.BranchSuffixFor`, `TypeNamesFor` in `internal/config/precedence.go`).
  `wt config` prints each value with where it came from.

### `internal/commands/*`

| Package | Owns |
|---|---|
| `kit` | what every command shares: `Context` (repo, config, user config, warnings), finding worktrees from `<work>` and `<pattern>`, the GitHub client and its cache, tables, signal handling, `NotePending` and `NoteLock` for the run log, and where T3 Code and Orca put their worktrees, read from their own settings (`t3.go`, `orca.go`) |
| `provision` | `wt new`, `checkout`, `setup`, `init`, `config`, `port`, `hook t3-create`, and the provisioning a new worktree gets |
| `retire` | `wt remove` and `wt sweep`: take a worktree away, or quarantine it, once nothing in it would be lost |
| `quarantinecmd` | `wt restore` and `wt purge`, which end a quarantine |
| `refs` | `wt refs sweep`, `swept`, `restore`, `purge`: the pin store under `refs/wt-swept/` |
| `synccmd` | `wt sync` (the overview), `wt sync rebase`, `wt up`, `push-to`, `wt sync doctor` |
| `syncrun` | what a run is made of that rebase, up, resume and the keeper share: trunk's fast-forward, own remotes, the push, sessions, finishing a rebase and a stack, the run's `--json` journal |
| `syncfix` | `wt sync resume` and `wt sync undo` |
| `syncwait` | `wt sync wait`: follows a run's log; reads only |
| `synckeep`, `synckeep/keepstate` | `wt sync keep`, the launchd keeper; `keepstate` is its state file, lock and job, below `synccmd` so the overview can read them |
| `session` | `wt session` and `wt attach` |
| `admin` | `wt doctor`, `migrate`, `adopt`, `pr`, `hook claude-*`, `repos`, `t3` |
| `supersetws` | registering a worktree as a Superset workspace, and deleting it |
| `commands` (the root package) | `wt list` and `wt status`, and the tests that cross command packages |

Inside the family, from `go list` (`make arch-docs` writes this table):

<!-- imports:begin commands -->
| Package | Imports, of the command packages |
|---|---|
| `commands` | `kit`, `session`, `synccmd`, `syncrun` |
| `admin` | `kit`, `provision`, `retire`, `supersetws`, `synccmd`, `syncrun` |
| `provision` | `kit`, `supersetws` |
| `quarantinecmd` | `kit`, `supersetws` |
| `refs` | `kit`, `retire` |
| `retire` | `kit`, `supersetws`, `syncrun` |
| `session` | `kit` |
| `supersetws` | `kit` |
| `synccmd` | `kit`, `retire`, `synckeep/keepstate`, `syncrun` |
| `syncfix` | `kit`, `syncrun` |
| `synckeep` | `kit`, `synccmd`, `synckeep/keepstate`, `syncrun` |
| `synckeep/keepstate` | `kit`, `syncrun` |
| `syncrun` | `kit` |
| `syncwait` | `kit` |

None: `kit`.
<!-- imports:end -->

### The domain packages

| Package | Owns |
|---|---|
| `wtsync` | the sync engine: parsing `.wt-sync.yaml` (`Parse`, `LoadFromRef`), the simulation (`SimulateRebase`, `Assess`), the strategies, the rebase driver (`Rebase`, `Resume`), stacks (`ReadLine`, `ReadHolder`), steps (`RunDeferred`, `each_commit.go`), safety refs, the lock, the handover, `Undo`, `Doctor` |
| `repo` | discovers a repository and its worktrees; every fact comes from git, never from a path's shape |
| `git` | a thin wrapper over the git CLI, typed answers to a few of its questions (`ask.go`, `remote.go`), the stop a signal makes (`interrupt.go`: `Interrupt`, and `UnlessInterrupted` for a change wt makes without a command), what counts as a writing command (`writes.go`), and the reaper that stops what wt started when wt is killed |
| `giturl` | git remote URLs read as text: which carry a secret (`HasCredentials`), how one is printed (`Shown`, `Redacted`), and how text that may hold one is (`RedactText`), whether two name one repository (`SameRepository`), the host and path of one (`HostAndPath`) and whether one is a path on this machine (`IsLocalPath`) |
| `printable` | text other people wrote (a commit's subject, a pull request's title, a lock's reason) without the characters a terminal obeys |
| `config` | `bin/worktree/worktree.conf` (or `worktree.toml`) and the user's `~/.config/wt/config.toml` |
| `naming` | work name ↔ branch ↔ path (`Scheme.Branch`, `Scheme.Dir`); by default the path tail is the branch name, but a branch suffix or type names of its own (`WORKTREE_BRANCH_SUFFIX`, `type_names`) make them differ: `feature/login` can live at `feat_wt/login`. `Scheme.Classify` and `ToolLayout` name the layout a path is in: wt's, Superset's, T3 Code's, Orca's or none |
| `agents` | the Claude and Codex sessions and other processes in a worktree, and stopping them |
| `quarantine` | moving a worktree out of the way by renames only, with `recovery.json` as its journal |
| `refpins` | the store under `refs/wt-swept/` |
| `runlog` | the copy of what one `wt up` or `wt sync` run prints, and each locked worktree's pointer to it |
| `jsonout` | the shared `--json` vocabulary: steps, outcomes, problems, the list that is never null (`List`), the journal, the plan token |
| `reposel` | roots, profiles and the repositories a `--all`, `--roots` or `--profile` command runs across |
| `github` | pull requests through `gh`; writes nothing to GitHub, but `CheckoutInto` runs `gh pr checkout`, which changes the local checkout and sets up its branch, remote and push config |
| `superset`, `devports`, `timemachine` | the optional outside tools, each bounded and silent when absent |
| `atomicfile` | replacing a file through a temporary one and a rename: `WriteDurable` (fsynced first) for what a later command decides from, the handover, the stack record, the push record, what is owed and the keeper's state, and `Remove` to delete one; `WriteUnsynced` for what is made again when lost, the PR cache and the run log's pointer |
| `find`, `textwrap`, `colour`, `about` | fuzzy matching, wrapping, colour, `wt about` and the embedded what's-new |

What each imports, from `go list` (`make arch-docs` writes this table);
`runlog` imports `wtsync` for `ProcessRunning` and the locks, and `quarantine` imports it
for `RenameKeepingPush`:

<!-- imports:begin domain -->
| Package | Imports, of this module |
|---|---|
| `about` | `textwrap` |
| `agents` | `git`, `giturl`, `printable`, `repo` |
| `atomicfile` | `git` |
| `config` | `naming` |
| `git` | `giturl`, `printable` |
| `github` | `git`, `giturl`, `printable` |
| `quarantine` | `git`, `repo`, `wtsync`, `schema` |
| `refpins` | `git`, `giturl`, `repo` |
| `repo` | `config`, `git` |
| `reposel` | `config`, `repo` |
| `runlog` | `atomicfile`, `wtsync` |
| `superset` | `git` |
| `timemachine` | `git` |
| `wtsync` | `agents`, `atomicfile`, `config`, `git`, `giturl`, `printable`, `repo` |

None: `colour`, `devports`, `find`, `giturl`, `jsonout`, `naming`, `printable`, `textwrap`.
<!-- imports:end -->

Outside `internal/`: `schema/` embeds the JSON Schemas (`schema.All`), `shell/`
the shell layer `wt shell` prints, `compat/` the `worktree_functions.sh`
contract for `wt shell --compat`, `mods/wt` the Claude Code mod, `test/` the
bats suites.

## The flows

### `wt new`, `wt checkout`, `wt remove`

`wt new` (`cmd/wt/new.go`) hands four functions to `runCreate`: the plain
run, `--dry-run`, `--dry-run --json` and `--json`. The plain run is
`provision.New` (`internal/commands/provision/new.go`): `kit.ParseWork` turns
the spec into type, work and branch, `ctx.Scheme().Dir` gives the path, and,
without `--base`, `new_base.go` fetches trunk (`fetchTrunk`), picks local trunk
or `origin/<trunk>` (`chooseNewer`), and moves local trunk up only when no
worktree has it (`bringTrunkUp`, over `repo.FastForwardBranch`); `AddAndProvision` runs `ctx.Repo.AddWorktree`, excludes the folder from Time
Machine, then `setup` (developer config copied, caches cloned, `provision.sh`,
submodules, the build command) and `supersetws.Register`. `wt checkout` is the
same with `provision.Checkout` and `CheckoutAdd` putting the worktree on an
existing branch. `wt hook t3-create` (`provision/t3.go`) puts T3 Code's branch
at T3 Code's path with the same parts, and `t3Base` applies trunk's rule to
whichever base T3 names. The JSON forms plan with `PlanNew` / `PlanCheckout`, and
`--expect` compares the plan's token before anything is made; every side effect
reports through a `CreateJournal`.

`wt remove` (`cmd/wt/remove.go`) calls `retire.Remove`, which reaches
`removeWorktreeResult` in `internal/commands/retire/remove.go`: `planFor`
reads everything that could be lost (uncommitted and untracked files, commits
on no other ref, sessions and processes in the worktree, a git worktree lock,
a live `wt-sync.lock`, whether the branch has landed), `Plan.Render` prints it, a `--expect` token is
checked, `refusal` refuses what `--force` does not cover, a confirmation
re-reads the plan and refuses if it changed, and only then `plan.run`. Its
`Plan.remove` takes `wt-sync.lock`, checks the checkout and the sessions once
more under it (`recheck`), and deletes the checkout or, with `--move-to`, moves
it into the folder (`beginQuarantine`, `moveIntoQuarantine`). An unmerged
branch wt made is renamed only when `nameInUse` (`retire/name_in_use.go`, over
`wtsync.NameInUse`) finds nothing that knows its name. A merged branch
it deletes is pinned first (`refpins.BranchPins`), so `wt refs restore`
can bring it back. `wt sweep` (`retire/sweep.go`) does the same for every
landed worktree. [remove.md](remove.md) lists every check.

### `wt sync`, the overview

`synccmd.Sync` (`internal/commands/synccmd/sync.go`) fetches trunk, reads the
declaration from origin/<trunk> (`SyncDeclaration`, `wtsync.LoadFromTrunk`:
never from a working tree, since it names executables) and assesses every
worktree with `assessAll`, a few at a time. Each worktree is assessed by
`wtsync.AssessOwn` / `AssessTo` (`internal/wtsync/triage.go`), which runs
`SimulateRebaseTo`
(`internal/wtsync/replay.go`): the rebase replayed in the object store, the
strategies applied at every stop, nothing of yours touched. The class
(conflict-free, recipe, contested, divergent, ...) and group come from the
assessment (`SectionOf`, `ClassLabel`). `SyncJSON` / `OverviewOf` prints it as one
object, through `SurveyRepo`, which also reads the stack relations the text
leaves out.

### `wt sync rebase`, plain

`synccmd.SyncRebase` → `RunSync` → `RunPlan.run`
(`internal/commands/synccmd/sync_run.go`), in this order:

1. usage checks (`--each-commit`, `--onto`, `--alone`, `--stack`, `--layer`
   patterns via `wtsync.CheckLayerPatterns`), and `declare` reads the
   declaration;
2. `--expect` against the overview's token; local trunk is fast-forwarded
   when safe, here or at the later step `trunkMoment`
   (`synccmd/trunk_moment.go`) names for a run that can still be refused for
   its token or its line;
3. with nothing named, `selectReady` takes the ready worktrees;
   `selectBranches`, `readStack`, `readOwed`;
4. `triage` asks the one question (idle sessions, more than one worktree);
5. `lockAll` takes `wt-sync.lock` in the git dir of every worktree the run
   rebases (local trunk's fast-forward in step 2 is not under it) and
   refuses one that changed since triage, a branch no longer at the tip it
   was assessed at (`Assessment.Tip`) among them;
6. `rebaseOne` per branch: `syncrun.TrackedRebase` around `wtsync.Rebase`,
   timings reported by `syncrun.ReportTimings`;
7. the follow-ups, the counts line, and `syncrun.PushAtEnd`, whose
   `OfferPush` pushes the commit the finish left (`PushTarget.Tip`) and
   refuses a branch that moved since.

`wtsync.Rebase` (`internal/wtsync/rebase.go`) refuses a request that cannot
start a rebase (`Request.validateStart`; `Resume` and `Adopt` ask
`Request.validate`) and a worktree that is no longer on the branch at the tip
it read (`driver.checkedOut`), writes the
safety ref (`WriteSafety`), plans version lifts and checks, starts `git rebase
--interactive --empty=drop --no-update-refs --no-gpg-sign` with its own marks in
the list, and `driver.drive` loops: at each stop the strategies resolve
what they own; a stop nobody owns becomes a handover (`driver.handover`);
`driver.finish` ends it. Git's own files for a rebase are read in `sequencer.go`.

wt edits the rebase's list in its own process: `todo.go` says what goes in
(`todoPlan`), `todo_edit.go` does it (`applyTo`) and takes it out again
(`withoutStops`), and `todo_git.go` has git take the list. Git alone can make the
first list, so `driver.startEdited` starts the rebase twice. The first start
copies the list out and fails, which leaves nothing behind. The editor of the
second takes the edited list if git's is still the same, and notes the commit of
an `--edit` in `wt-sync-edit`. The list of a stopped rebase is on disk and is
copied back through `--edit-todo`: `driver.editRestOfTodo` in a resume, `StripStops`
where the run lets go.

Which commits are checked and which layer steps run is decided by `check_calls.go`
and `Deferred.isDue`, for the driver and for `wtsync.RewriteDue`, which predicts
a run's checks and steps before it starts. The tail after a finished rebase is
`syncrun.Finish` (its `CompleteRun` plus the stack's layers through
`FinishLayers` and the journal's record). `CompleteRun` writes every step that is
due to the owed record and pins the rebased tip (`wtsync.StepsRecord`), moves the
branches below that are in no worktree, then runs the steps through `wtsync.RunAfterSteps`: each one's commit is written down before
git makes it, and the step leaves the record after it. The tip wt left goes from step to
step (`StepsEnd.Tip`) and on to the layers, the journal, the push and its record; no
later reading of the branch takes its place, so a commit somebody else makes meanwhile
is neither pushed nor taken for the run's (`StepsEnd.Moved`). A run stopped anywhere in
between is finished by `wt sync steps` or taken back by undo from that record
(`wtsync.SettleOwed`, `stoppedAtOwnTip`); one stopped before the first write is
told apart by `wtsync.CutShort`, and one stopped before its branches moved
is refused by steps, which moves none (`wtsync.StoppedAfterRebase`). A `--stack`
run is taken up by resume instead, from a handover written before all of that
(`wtsync.SettleHandover`): it lists each write before the write is made, and goes
only once the layers are settled and what comes next is on disk
(`syncrun.EndStack`). Finish is shared with resume, as
are `syncrun.HandOver` at a stop and `syncrun.PushAtEnd` at the end. `wt up` is `synccmd.Up`: the same run
with the one worktree named and `--if-ready`, and it also works in a repository
with no `.wt-sync.yaml`.

A run that names one worktree can still move more than that one, in two ways,
both without `--stack`:

- **A stack of worktrees.** `wtsync.Parents` relates the branches checked out
  in worktrees: each one's parent is the nearest other worktree branch that is
  its ancestor. `selectBranches` widens each named branch to its whole stack
  (`wtsync.Members`), says so (`… is a stack with …: rebasing all of them`),
  and rebases them parents first, each in its own worktree. This is what
  `wt up` does in a worktree whose branch sits on, or under, another
  worktree's. `--alone` takes the named one only.
- **Loose layers.** Branches in no worktree whose tips are on the commits a
  rebase replays (`wtsync.ReadLoose`, `RunPlan.readLoose`) are moved to the
  replay of their commits afterwards (`moveLoose`) and come back with undo,
  but only when the rebase replayed the line one for one: the same number of
  commits, in order, with the same subjects. A rebase that drops a commit
  trunk already carries or folds one leaves every loose layer where it was,
  with the reason (`LooseLine.Move`); commits a deferred step adds afterwards
  are not part of that comparison. A backup
  name, a `fixup!` tip or a line with a merge is left and named.

`--stack` is the other model: one worktree's line, whose layers are branches
on it (in a worktree or not), moved by one rebase of the top. A `--stack`,
`--onto` or `wt sync steps` run turns the stack of worktrees off.

### A stack run (`--stack`)

1. **Read the line.** `syncrun.ReadLine` (`syncrun/line.go`) calls
   `wtsync.ReadLine` (`internal/wtsync/stack_line.go`): every local branch
   whose tip is on the line, or the `--layer` names and patterns, minus backup
   names; without `--layer`, `SkipStrays` moves to Skipped a branch with no
   commits of its own that has uncommitted changes in another worktree.
   `readSides` adds the side branches (`wtsync.ReadSides`).
2. **Plan.** `RunPlan.readStack` reads each layer's holder
   (`syncrun.ReadHolders` → `wtsync.ReadHolder`), builds the `syncrun.Stack`
   (`StackOf`, `SetSides`), the context gaps a fold would open, and prints it
   (`PrintLayers`). A fold is refused here for what its line holds
   (`wtsync.PlanFold`: a reorder, then a fixup's target, then a `move!`
   commit), before the worktree is assessed; the look reads the same
   function, then the verdict, the lock and the needs in the run's order
   (`gateFold`).
3. **Rebase.** One `wtsync.Rebase` of the top branch. Its todo marks each
   layer's tip; the run writes the new tips under `refs/wt-stack-map/<epoch>/<n>`
   (and side branches under `refs/wt-stack-fork/`), keeps its record (`wtsync.ReadStackRecord`) in
   `wt-sync-stack/<epoch>.json` in the common git dir, and per-layer steps
   (`each: layer`, `fold: owner`) run at each layer's tip inside the rebase.
   `--autosquash` folds fixups; `--each-commit=targets` checks at each layer
   tip and each fold target. A fold also takes a line with no layer branch
   (`layerlessRefusal` says what it does not); local trunk then waits
   (`trunkUnderLock`) for the checks under the lock, which read the layers, side branches and own remote
   again (`changedSinceRead`). The look at a fold's checks
   (`wt sync <worktree> --stack --autosquash --each-commit=targets`) makes this
   same rebase in a scratch repository (`wtsync.LookAtChecks`); what it does
   differently from a run is in `internal/wtsync/line_look.go`.
4. **Finish.** `syncrun.FinishLayers` reads the stack's record, which the
   run or resume amends, and calls `syncrun.checkAndMoveLayers`
   (`internal/commands/syncrun/stack.go`; its phases are `guardEdit`,
   `guardFold`, `guardMessages`, `verifyTips`, `moveLayers`, `reportLayers`,
   `finishMoved`) checks every new tip, runs the tree guard
   (`wtsync.TreeGuard`) on a fold and refuses one that left git's squash
   template as a message (`wtsync.TemplateLeaks`), and moves each layer
   branch; a layer checked out in a worktree is moved there too, its files
   with it. A layer a holder holds is left, and named. What a layer's row says
   is decided in `layer_row.go` and printed from `layer_report.go`. The finish
   returns a `syncrun.StackRun` (`stack_run.go`): the run's working state, which its push
   is decided from, with the `syncrun.Stack` that `--json` prints as its
   `Report`.
5. **Push.** A `--stack` line is offered to a push, now or later, only when
   `StackRun.Pushable` says its finish verified it, and only at the tip the
   finish left. With `--push` (or a yes), `syncrun.PushStack` pushes the moved
   layers and the line's branch in one `git push --atomic` per remote, each
   ref over a `--force-with-lease` on the commit the record holds for it
   (`StackRecord.Pushes`, read from `Own` before anything moved, so a resume
   leases on the run's value, not on a later fetch, and the push command printed
   for a layer is built from the same entry). A layer with no remote branch is
   in it only where `wt sync push-to` recorded its destination, over the lease
   that the branch does not exist, and never for a layer with no commits of its
   own. Every layer a push publishes gets the branch and push URL added to
   `branch.<name>.wtPushed` (`Repo.AddPushed`), which `BranchPush` reads as gone
   where that remote branch is missing; a created one also gets the upstream,
   unless one was set since. Where the note cannot be written the record keeps
   the item (`PushRecordItem.MarkOwed`) until it is, and does not push it again.
   A run holds the line's worktree lock from its push's last reading to the
   settling of its record (`StackRun.HoldLine`), a resume the lock it took over;
   `syncrun.PushAtEnd` releases it before `OfferPush` asks anything. What the
   stack's push leaves out goes to `OfferPush` as before, less the line's own branch: no run or resume offers a
   `git push` of a stack's line (`StackRun.withoutLine`, `StackRun.OfferJSON`), so it
   goes only over the lease, endpoint and destination in the record; with `--no-push` or nobody to ask it pushes
   nothing. A run or resume that leaves a record ends with `push: wt sync push
   <work> --stack` (`syncrun.SayPushLater`). A moved layer with nowhere to push
   whose siblings' records follow one pattern is told the `wt sync push-to`
   command (`Own.SiblingPushTo`); nothing is recorded, and the line that counts what is
   left names every moved layer nothing says where to push. A record whose runs
   disagree on a destination ends pointing at `--dry-run` instead. It
   refuses the whole push, printing the per-branch commands, when the line was
   not left pushable, the line's branch has no safe push, a layer the run left
   unchanged is not level with its remote branch (`unsentLayer`, as the later
   push checks it), or a remote's push URL is no longer the one recorded. After a
   transport failure it reads the pushed refs back (`wtsync.RemoteBranchTips`)
   before saying where each branch is. The push and the read-back go to the
   endpoint URL the record holds, not the remote's name, and wt moves the
   remote-tracking refs itself.
6. **Push later.** A run or resume that ends with branches unpushed
   (`--no-push`, a no, nobody to ask) calls `syncrun.KeepStackPush`, which keeps
   a `wtsync.PushRecord` for the line: each branch's `BranchPush` (remote,
   lease, endpoint, tracking ref) and the tip the run left it at, the layers it
   left out, and what it did with every layer (`PushRecord.Layers`: moved,
   unchanged or held, with the tip it left). A stack whose layer moves stopped
   part way is declined (`StackRun.declined`, set by `checkAndMoveLayers`): it pushes
   nothing and keeps no record. A run writes it while it still holds the line's lock
   (`finishRebase`, or the resume before its push), from the tip it left, and
   `syncrun.SettleStackPush` takes out what its push sent, only while it is
   still the record that run wrote. Unpushed runs add up: `wtsync.AddPushRun`
   keeps the earlier runs' contributions (`PushRecord.Earlier`, oldest first;
   the record's own fields are the newest run's), and `PushRecord.Merged` is the push they make:
   per branch the newest run's tip over the oldest run's lease, or over the
   newest's where the leases differ (`MergedItem.LeasesDiffer`), and a
   `PushConflict` when the runs disagree on the remote branch or the endpoint.
   A push reads the remote of every branch whose leases differ before it pushes
   anything (`recordedPush.settleLeases`) and goes on only where each is at the
   newest lease, which it is then still leased on. A run that moved nothing, or that is not
   pushable (a check failed or owed), leaves the record as it is; a run owing
   only deferred steps is kept (`StackRun.KeepsOwed`), and the push refuses while
   `wtsync.ReadOwed` names a run the record holds (`syncrun.owedBlock`) until
   `wt sync steps` removes that owed record (`syncrun.ReadOwing` first holds
   the line to the recorded tips); every write gives it a new
   `Rev`, which `ReplacePushRecord` compares with the epoch and time, so a settle made from
   an older read is refused; a push that sends everything removes it, and one that sends some
   takes those branches out of every run. A moved layer left out with no remote
   branch (`PushLeft.Own`) keeps its run in the record after everything else is
   sent (`PushRecord.Awaiting`): a later push reads it again
   (`recordedPush.awaited`) and creates it once a destination is recorded, while
   the local branch is at the saved tip and no remote branch is there. The push
   it resolves is added to that run before anything is sent (`saveCreations`),
   so a retry uses the same destination and lease, unless
   the layer is noted as published there since: then the remote settles it and it
   is never sent again (`alreadyPublished`). One found at the saved
   destination is settled only after `ls-remote` agrees. A layer whose remote
   branch was gone, or that was emptied, keeps nothing. `wt sync undo` takes out the undone
   run's contribution only (`ForgetPushRecordOfRun`, by epoch), with the runs
   whose owed record it wrote over (`PushRecord.OwedClearedBy`, written by
   `wtsync.MarkOwedCleared` before the owed record changes). No run reads it.
   `wt sync push <work> --stack` (`syncfix.SyncPushLater` →
   `syncrun.PushRecorded`) holds the line's worktree lock, as a run and undo do (not with
   `--dry-run`, which only reads, the remotes included: `predictPushes` runs
   `git push --atomic --dry-run` per remote, with the push's leases), from reading the record to replacing it (`wtsync.ReplacePushRecord`, only
   while it is still the record pushed from), re-reads it after the question,
   and refuses with no record, with a branch no longer at
   the newest run's recorded tip, with a conflicted branch or a differing lease
   the remote is not at, with a layer it does not send that is not
   at its recorded tip or not level with its remote branch (`unsentLayers`), or when
   `checkEndpoints` fails, all before pushing, and
   otherwise goes through the same `pushRemotes` as step 5 over the recorded
   leases, fetching nothing. A refusal over conflicted branches is printed once
   (`saidRefusal`).
   A layer that pushes under another name is pushed to what `wt sync push-to
   --branch` recorded for it (`synccmd.SyncPushToBranch`; the record is read for
   a branch with no worktree like any other). The line's own branch is left out
   of both pushes when `BranchPush.Creates` (no remote branch yet, nothing
   recorded), unless `PushOptions.PushLine` (`--push-line`).
   `--forget` (`syncfix.forgetPushRecord`) drops the record under the records'
   flock and does nothing else; it removes a record it cannot read too.
   `--unrecorded` (`syncrun.PushUnrecorded`) is the push of a line no run
   recorded, under the same lock and never without the flag. `readUnrecorded`
   reads the line as a run does (`syncrun.ReadLine`) and takes every lease
   from `PushesOf`, so from `Own.BranchPush`: the remote-tracking ref, for a
   rebased branch only where `formerTip` holds. It refuses a line with a push
   record, one a rebase or a stopped run holds or that owes steps
   (`inProgress`), and one with a branch that has no safe push and is off its
   remote branch (`unsentLayer`). After the question it reads again and pushes
   only an unchanged reading. Before it sends anything it writes the items as
   a push record marked `Unrecorded`, with no epoch, so a push cut short is
   taken up by the plain push over the same leases; afterwards it removes the
   record, but for a publication it could not note and a branch whose push
   ended with the remote unread. It goes through the same
   `pushRemotes`, with advice of its own on a failure: no run is behind it, so
   it never names `wt sync undo`.

### Stop, resume, undo

A stop nobody owns leaves the worktree mid-rebase with what the strategies
resolved staged: `syncrun.HandOver` writes `wt-sync-plan.md` (for the person)
and `wt-sync-state.json` (for wt) into the worktree's git dir and keeps the
lock (`Lock.Keep`). In a stack of worktrees, a parent's stop is put back
instead, so no child is left on commits its parent no longer has. That is per
branch, not for the whole stack: a refusal before anything moved refuses the
whole stack (`refuseStack`), but once rebases have begun a failure refuses
only the branches above it (`refuseAbove`), so parents and siblings already
rebased stay rebased while a child is handed over.

A `--stack` run whose rebase is done also has a handover, with `Settle`
filled in, from before its first step until `syncrun.EndStack`: on disk while the
run works, so resume and undo refuse while its process may still run, or for
`LockExpiry` where it ran on another host (`State.AtWork`), and `steps` and
`rebase --stack` name the two (`wtsync.SettlingWay`). A resume of one runs no step: `wtsync.TakeUp` finishes the writes
the run was stopped between, and refuses a line that moved; then the layers are
settled, and the steps and checks not run stay owed, for `wt sync steps --stack`.

`wt sync resume` is `syncfix.SyncResume`: it checks the worktree is what the
run left, takes the lock over (`wtsync.TakeOver`, which only displaces the
lock the state file names), and drives `wtsync.Resume` to the end, then the
same `syncrun.Finish` as a run.

`wt sync undo` is `syncfix.SyncUndo` → `wtsync.Undo`
(`internal/wtsync/undo.go`): every ref the newest run moved (all safety refs of
its epoch) is reset, after every checkout involved is locked, the worktrees
and the run's safety refs are read again under those locks (a branch that is no
longer where the first listing had it, `undo.relist`, or a run that moved more
since refuses the undo), and each checkout is checked
clean, not mid-rebase and free of busy sessions. A branch that moved since the
run is refused; `--force` pins its current tip first, so the forced undo can
itself be undone. A branch that was deleted since stays deleted: undo names the
`git branch` command that brings it back, and puts back the others. A handed-over
rebase is aborted only after every branch passed, and its plan and state file go
only once every branch is back, so an undo that stops part way is finished by the
next one. A branch with a later run refuses the undo, `--force` or not, also when that
run was undone (`laterRun`); the refusal names the commands that finish the stopped run
or give it up by hand (`planWay`). Only a later run that ended at the very tip this undo
puts back passes. The pins of a forced undo do: they are a run of their own, and while
the plan of the run they belong to is still there, undo goes on with that run
(`runToUndo`).

A reset or an abort would also replace a file git does not track where the
commit it goes to has one, ignored files included. `AskInTheWay`
(`internal/wtsync/in_the_way.go`) finds those, against the live index and the
disk. Undo asks it for every checkout before it writes a pin or aborts
anything, and one such file refuses the whole undo. A run asks before it puts its
own failed rebase back (`driver.putBack`): with a file in the way the rebase
stays where it stopped, and `HandOver` leaves its state file, so undo knows the
rebase as the run's once the file is moved.

### `wt sync wait`

A verb that logs (`verb.logged` in `cmd/wt/sync.go`: up, rebase, steps, resume)
starts `runlog.Begin` in `withVerbContext`; what it prints for a person (stderr,
and stdout unless `--json`) is copied into `.git/wt-sync-logs/`. The log is
named in the own git dir of each worktree the run works in: first in
`wt-sync-run-pending.json`, by `kit.Context.NotePending` (the worktrees named
before the fetch, every one of the run once `selectBranches` has them, a
resume's before `readHandover`), then in `wt-sync-run.json`, by `NoteLock` at each
lock the run takes. A pointer is written only under the worktree's lock, so the
pending file stands beside it; it is written and removed under the git dir's
flock (`internal/runlog/pending.go`). `Execute` writes the exit code with
`runlog.EndActive` into the `.end` file beside the log.

`syncwait.Wait` prints the log as it grows and exits with the code from the end
file. Which run it follows is decided in `syncwait/choose.go`. `waiter.choose`
takes the one that holds the lock, the pointer's or the pending one by the pid in
`wt-sync.lock`; else the pending one while it is going; else the pointer's, which
may still run after it let the lock go; else the last one to end, unless that was
before the wait began and `--last` is not given. With none the wait looks again
until its timeout (a minute without one), and then refuses. While it follows one,
`waiter.overtakenBy` moves it to a run that has taken the lock since. A log with no
end whose process is gone (`wtsync.ProcessRunning`) is a run that died. The wait
takes no lock and writes nothing.

## The safety model

wt's job is to move branches without losing anything. Every change keeps these:

- **No lost commits or refs.** Before a run rewrites a branch it pins the old
  tip under `refs/wt-sync/<branch>/<epoch>` (`WriteSafety`, which refuses to
  overwrite). Where it ended is `refs/wt-sync-result/`, a fast-forward from the
  branch's own remote `refs/wt-sync-ff/`. `wt remove` and `wt sweep` pin a
  branch they delete under `refs/wt-swept/<run>/`, its config section beside
  the pin (`refpins.ConfigRef`); quarantine pins under
  `refs/wt-quarantine/`. A branch wt deletes or rewrites is pinned first. A run
  drops a safety ref by itself only for a move that did not stand: a rebase
  put back, or a layer move that was refused or failed and was rolled back to
  its old tip (`holdUnpinned`, which names in the layer's reason a pin it
  could not drop). That includes a branch someone else moved meanwhile:
  it then has no pin from this run and is held. Otherwise the pins go when
  you run `wt refs purge`, `wt purge` or `wt sync doctor --prune`.
- **What is left to do is written down first.** A run writes down the steps it
  owes, and pins the rebased tip, before the first step runs and before a layer
  moves; when it cannot, it runs none and moves none.
- **No lost files.** A worktree with tracked changes, or a rebase in progress,
  is not rebased or moved, and `wt remove` refuses it unless `--force` names
  what may go; remove also counts untracked files and commits on no other ref.
  Quarantine moves by rename only.
- **A question about a worktree is answered from that worktree.** git sets
  `GIT_DIR` and its relatives for the aliases, hooks and `rebase --exec`
  commands it runs. `Execute` takes them out of the environment before anything
  asks git (`git.LeaveCallersRepository`), and a command starts from
  `git.StartDir`, not `os.Getwd`.
- **No lost stash.** wt never runs `git stash`; the stash is shared by every
  worktree of a repository.
- **One run per worktree** ([sync-declaration.md](sync-declaration.md#locks--one-run-per-worktree)). `wtsync.Acquire` takes `wt-sync.lock` in the
  worktree's git dir atomically. A lock is live (`LockLive`) while it is
  younger than `LockExpiry` (30 minutes), or for as long as its process still
  runs (`ProcessRunning`, which also tells a reused pid by its start time;
  what cannot be told counts as running). A handover keeps its lock; resume and
  undo take it over. `wt remove`, `wt sweep` and `wt migrate` leave a worktree
  whose lock is live (`wtsync.HeldFor`), and take it themselves while they change
  one (`wtsync.AcquireAs`): the lock records which took it (`LockBy`), and theirs
  is live only while its process runs. The lock covers the worktrees a run rebases and the
  layers it moves; local trunk's fast-forward is not under it, and has its
  own checks (`repo.FastForwardBranch`: trunk checked out nowhere, or in a
  clean checkout with nothing in progress and no busy session).
- **Held layers stay put.** A layer is held (`LayerHolder.Holds`) when its
  worktree is dirty, rebasing or bisecting, a session is busy or idle in it, a
  process works in it, another run's lock is live there, or where it stands
  cannot be read. A held layer is left and named; `--force` lifts only an idle
  session or a process (`Forcible`).
- **The tree guard.** A fold must not change what the line holds:
  `wtsync.TreeGuard`, called by `syncrun.checkAndMoveLayers`, compares the new tip
  with the old one (a fold in place) or with git's merge of the old line onto the target (a fold that
  moves; for a line with `move!` commits, with the old line replayed onto the
  target without them, and nothing a conflict stop resolved), leaving out the declared per-layer step paths and, for a moving
  fold, the conflicting regions a stop resolved. A path a person resolved at
  a conflict stop wt handed over (`State.Resolutions`, read from the index by
  `wtsync.ResolutionsAtStop` when resume goes on and carried through every
  handover) is taken whole as they resolved it, with what the old line
  changed in it after that commit (`resolvedAtStop`). What a person amended
  into the commit at a check stop (`State.Fixes`, `wtsync.FixAtCheckStop`) is
  merged into the line the result is compared to, and its paths are named in
  `resolvedAtStop` too; every other path is held to the merge. A failed guard moves no layer
  and says so; `wt sync undo` puts the folded line back. The result is
  `fold.guard` in `--json`.
- **A reorder is proved.** For a line with `order!` commits
  (`wtsync` `order.go`), `syncrun.checkAndMoveLayers` also holds the run to a replay wt
  drove itself and to the planned order (`wtsync.VerifyOrder`), before any layer
  moves or anything is pushed.
- **The command layer writes no ref or checkout.** Moves go through wtsync,
  behind its guards, and fast-forwards through `repo` (`FastForwardBranch` for
  trunk, `FastForwardCheckout` for a branch's own remote);
  `internal/commands/git_writes_test.go` fails on a call
  of `internal/git` in a non-test file there unless its subcommand is on the
  test's list of reads or the site is on its allowlist, which names each one
  and its guard (a checkout in a
  worktree wt just made, the fetches into remote-tracking refs and pins, the
  leased pushes of `wt refs`). A subcommand the test was never told of fails.
- **Undo restores refs and the files checked out on them.** It resets each
  branch to its safety ref (`git reset --keep` where the branch is checked
  out, `update-ref` where it is not), takes back a fast-forward, and aborts a
  handed-over rebase. Its checks come first and protect what a reset would
  throw away: every checkout involved must be clean, not mid-rebase (but for
  the run's own handover) and free of busy sessions, with no untracked or
  ignored file where the old tip has one, and a branch that moved since the run
  is refused.
- **A signal stops the whole run.** `git.Interrupt` kills the commands under way,
  and no command that writes (`git.Writes`) starts after it. A change wt makes
  itself, a move, a record, a lock or a file copied into a new worktree, is
  inside `git.UnlessInterrupted`: the handler waits for one under way, and none
  starts after. So what the handler then reports is what is on disk. The
  brackets are short and hold no lock the handler takes. The handler's own git
  that writes sets `Opts.AfterInterrupt`; its record of how the run ended goes
  through `atomicfile.WriteUnsynced`. Two long operations are outside the
  brackets, not waited for, and may go on until wt exits: the deletion of a
  purged folder's tree, and the clone of a cache directory (`cloneDir`), with
  the removal of what an earlier clone left. Clearing the lock of a process that
  is gone (`breakLock`) is outside too, as it holds a flock the handler takes.
  A signal may also leave a scratch file, or an empty parent directory made for
  a file that was then not written.
- **The declaration comes from trunk.** `.wt-sync.yaml`, and the strategy
  scripts it names, are read from origin/<trunk>, so a feature branch cannot
  change which strategies resolve its conflicts or which steps are declared.
  The commands the steps run (`each_commit` checks, deferred steps) run in the
  worktree, so what they execute, a Makefile or a script there, is the
  branch's own.

## On-disk state

In the repository's common git dir (the main checkout's `.git`):

| File | Format | Written by | Read by |
|---|---|---|---|
| `wt-sync-logs/` (a log and its `.end` per invocation) | none | `runlog` | `wt sync wait` |
| `wt-sync-stack/<epoch>.json`, `<epoch>.alone` | 1 (`StackFormat`); the `.alone` mark none | a stack run: the record of its layer moves, `settled` once they are over, and the mark of an `--alone` run that moves no layer (`wtsync.MarkAlone`) | `FinishLayers`, resume, undo |
| `wt-sync-push/<branch>.json` | 1, and per run `layersRead` | a stack run left unpushed (`syncrun.KeepStackPush`): the line's recorded leases and tips for a later push, keyed by the line's branch (escaped) | `wt sync push --stack` only; removed by it (also `--forget`) and by undo, and added to by the next run of the line: one contribution per unpushed run. `--unrecorded` writes one for the length of its push |
| `wt-sync-owed/<branch>.json` | 1; 2 with `checks` | every run with deferred steps due, before the first of them runs, and again as each is done; it stays when a step failed or did not run. It holds the run's `--each-commit` mode, the run that wrote it (`by`), the branches in no worktree still to move (`unmoved`) and the commit a step is about to make (`committing`), and for a stack that ended with them the checks owed (`checks`), which keep it off its remote | undo, `wt sync doctor`, the next run (an owed layer step still runs at an unchanged layer), `wt sync steps` (keeps the mode), resume |
| `wt-sync-owed-before/<branch>.json` | 1 | a run or a forced undo about to write over what the branch owes: that record, by its epoch. An undo marks its run's entry `undoing`, with the tip it takes the branch from, before it puts the branch back. An entry whose safety ref is gone is left out the next time a run is added | undo of that run, which puts the record back; every reader of what is owed, for an undo stopped before that |
| `wt-sync-keep.json`, `.log`, `.lock`, `.err` | none | `wt sync keep` (`keepstate`, launchd) | the overview, `wt sync keep status`, doctor |
| `wt-pr-cache.json` | none (a cache, with a `version` of its own) | `kit` | `wt list`, `wt sweep` |

The handover's `wt-sync-state.json`, the stack record, the push record, the two
owed records and a rebase's `wt-sync-layer-end` each carry `format`
(`internal/wtsync/format.go`). The handover and the stack record keep the one
they were created with, whichever build rewrites them; the writers of the others
set it.
A read refuses a format above the one its build writes (`NewerError`), so an
older build never reads a newer record in part or writes it back in its own
shape.

A handover, a stack record or an owed record with no `format` was written
before formats were kept (v0.21.0). A push record is judged by its runs, since
a wt through v0.26.0 gave an older record its own format when it added a run:
a run is older with no `layersRead`, with a moved layer left out that has no
`own`, or with a lease that has no `seen`. A rebase holding
`wt-sync-layer-start` was stopped by an older wt too. A read refuses each of
these (`OlderError`): it names the file, v0.26.0 as the last release that reads
it, and the command that finishes or drops the run there. A run, a resume or
an undo that would leave an older owed or push record unfit for the line is
refused before anything moves (`RefuseOlderPending`,
`RefuseOlderBeside` for the layers and side branches of a stack,
`undo.refuseOlder`). No
command changes or deletes one, except `wt sync push --stack --forget`, which
drops a push record it cannot read. `wt doctor` and `wt sync doctor` name each one still there
(`wtsync.UnreadRecords`), with the `rm` for one no command reaches.

In each worktree's own git dir (`.git/worktrees/<name>/`):

| File | Format | Written by | Read by |
|---|---|---|---|
| `wt-sync.lock` | none | a run, a removal, `wt migrate` (`wtsync.AcquireAs`) | every other run, removal and migrate, `wt sync wait`, doctor |
| `wt-sync-run.json` | none | `runlog`, on each lock taken | `wt sync wait` |
| `wt-sync-run-pending.json` | none | `runlog`, for a run about to work there that holds no lock yet; removed when it takes the lock, left by one that never does, replaced once that run is over | `wt sync wait` |
| `wt-sync-plan.md`, `wt-sync-state.json` | the state 1 (`StateFormat`), 2 with what a finished rebase left to settle; the plan none | a handover; a stack run, from the end of its rebase to the end of its layers | the person; resume and undo |
| `wt-sync-fold-index` | none | a stack run, while it runs | the run itself |

Inside the rebase's own directory, so git's abort removes them:
`wt-sync-layer-end` (format 1; what the last layer end left: where that layer
and the next one start and the layer state, which a resume's stack record also
keeps past the rebase's end), `wt-sync-folding` (what a layer's steps did to
HEAD, a step's commit recorded before it is made), `wt-sync-before`,
`wt-sync-edit`, `wt-sync-amended`, none with a format.

Refs: `refs/wt-sync/`, `refs/wt-sync-result/`, `refs/wt-sync-ff/`,
`refs/wt-sync-kept/`, `refs/wt-stack-map/`, `refs/wt-stack-fork/`,
`refs/wt-swept/`, `refs/wt-quarantine/`. `wt sync doctor --prune` and
`wt refs` clear the old ones.

In the repository's tree: `bin/worktree/worktree.conf` (or `worktree.toml`),
read from the checkout you stand in, else the main checkout's;
`bin/worktree/provision.sh`, run from the checkout you stand in
(`Repo.Root`); and `.wt-sync.yaml`, read from origin/<trunk> only. A quarantine folder holds `recovery.json`. Yours:
`~/.config/wt/config.toml`.

## The `--json` contract

`--json` output is read by programs, and one matters: gittree, which decodes
it and refuses to launch below the schema versions it pins. So:

- every shape has a JSON Schema in `schema/<name>.v1.json`, embedded by
  `schema.All` and printed by `wt schema <name>`;
- `x-version` is MAJOR.MINOR.PATCH; an added field or enum value is a minor;
  anything that breaks a reader (a rename, a removal, a changed type or
  meaning) is a new major in a new file, `*.v2.json`, never an edit to v1
  (`schema/schema_test.go` holds the major to the file name; the embed pattern
  in `schema/schema.go` names `*.v1.json`, so a v2 widens it);
- tests validate real output against the schemas (`testkit.ValidateJSON`)
  with every object closed, so a new field fails until the schema declares
  it; the shipped schemas stay open, so a reader tolerates an added field;
- [json.md](json.md) describes each field and keeps the changelog.

A change to the output updates the struct, the schema, its `x-version` and
json.md in one commit.

## Testing

Repository operations run real git on real repositories built per test. The
outside integrations are faked or kept away: gh, Superset, the Claude and
Codex sessions, tmutil (`testkit.FakeTmutil`) and devports
(`devportstest.Fake`).

- `internal/gittest`: `Isolate` keeps a package's tests off the machine
  (its own HOME, git config, PATH without claude or devports); `NewRepo`,
  `WithOrigin`, `Git` build and drive repositories; `NewStackLine`,
  `NewFoldLine`, `NewEditLine` build stacks for the sync tests.
- `internal/commands/testkit`: fixtures and fakes the command tests share (a
  fake gh, sessions, Superset), `Main` for `TestMain`, `ValidateJSON`.
- `<pkg>test` fixture packages (`synccmd/synccmdtest`,
  `provision/provisiontest`, `retire/retiretest`, `refs/refstest`,
  `quarantinecmd/quarantinecmdtest`): fixtures that run one command family,
  for its tests and the packages above it. Only tests import them.
- `internal/jsonout/jsonouttest`: `ListGaps`, which finds a `--json` list that
  could print null where its schema does not allow it.
- `cmd/wt` tests walk the command tree (help, examples parse, schema,
  completion); `test/*.bats` run the built binary.

`make test-unit`, `make test-fast`, `make test` and `make check`, and what to
run for which change: [testing.md](testing.md).

## Where to start

- **A flag.** Declare it in `cmd/wt/<command>.go`, carry it in the command
  package's options struct, say its default in the flag's usage where it is not
  obvious, and add an example if it changes how the command is used. A
  user-visible change adds a what's-new entry.
- **A sync strategy.** Implement `wtsync.Strategy` (`Name`, `Resolve`, refusing
  with a `*Refusal` what it does not own completely) in its own file, as
  `bullet_union.go` does, and add it to `kinds` in `internal/wtsync/strategy.go`,
  the one list Parse and the build both read. Document it in
  [sync-declaration.md](sync-declaration.md).
- **A step, or a step key.** `Deferred` and `EachCommit` in
  `internal/wtsync/config.go`; the runners are `defer.go` and
  `each_commit.go`; a `needs` value is `KnownNeeds` in `needs.go`, probed by
  `syncrun.Prober`.
- **A JSON field.** The struct in the command package (`syncrun/up_json.go`
  for runs, `synccmd/sync_json.go` for the overview, `jsonout` for shared
  parts), then the schema, its minor `x-version`, and json.md's section and
  changelog. A list is a `jsonout.List`, or a plain slice when its schema
  allows null; a new output object is a root in its package's
  `json_lists_test.go`, which checks that.
- **A new command.** A file in `cmd/wt`, added in `newRootCmd`'s group; the
  work in the family's package; `--json` only with a schema.
