# Worktree conventions

For agents and scripts that do more with worktrees than `wt new` and `wt list`:
moving, removing or scanning them, or building a tool, hook or skill on top of them.
The commands are documented in `wt <command> --help`. This page covers why the layout
is what it is, and the rules that follow from it.

## Why one convention

Many tools on this machine create or read worktrees: `wt`, Claude Code
(`EnterWorktree`, subagent isolation), Codex, Superset, Herdr, IDEs, git GUIs,
terminal tab titles, a team's repo-overview dashboard, and agents running shell
commands. Left to their defaults, each puts checkouts somewhere different:
`.claude/worktrees/`, `.worktrees/`, Herdr's and Superset's own directories,
`../<repo>-<work>`. The result is work nobody can find: a branch in progress that no
dashboard shows, a dev server running from a folder nobody remembers, a checkout
deleted with commits that were never merged.

One layout fixes that for both kinds of reader:

- **Tools** know where to look and where to create, so a worktree one tool made is
  found, provisioned, synced and cleaned up by the others.
- **The human** sees every piece of work on a repo in one folder beside it, in any
  tool that shows folders or git state, and can read from a path alone which repo it
  belongs to, what kind of work it is, and which branch it is on.

## The layout

```
<parent>/<repo>/                           the main checkout
<parent>/<repo>_wt/<type>_wt/<work>/       a worktree, on branch <type>_wt/<work>
```

| Choice | Why |
|---|---|
| Beside the repo, not inside it | Build tools, test runners, file watchers, search and IDE indexing all descend into folders inside a repo, and every repo would have to gitignore it. A sibling folder is outside all of that. |
| One `<repo>_wt/` folder per repo | A repo's worktrees sort next to it and stay out of the parent folder, which in one like `~/src/work/` can already hold dozens of entries. |
| The path below `<repo>_wt/` is the branch name | Nothing to translate: the path gives the branch and the branch gives the path. The exception is `wt checkout`, whose folder can have another name than its branch. |
| A type: `feat`, `fix`, `research`, `spike`, … | Folder listings and `git branch` read as a list of work grouped by kind. The type is the identity every tool reasons in; `WORKTREE_TYPE_NAMES` (or a person's `type_names`) only changes the word its branches carry, and the folders keep the type. |
| Out of Time Machine | On macOS wt excludes `<repo>_wt/` from Time Machine when it makes a worktree there, and a worktree it makes or adopts elsewhere by its own folder; never the main checkout. A worktree's commits live in the main checkout's `.git`, which stays backed up. Switched by `timemachine` in the person's own config, never by `worktree.conf`; see [Configuration](configuration.md#your-own-settings). |
| The `_wt` suffix on the type | Marks a branch as made for a worktree. |

A repo that wants plain `fix/login-crash` branches sets
`WORKTREE_BRANCH_SUFFIX=""`, and a person who wants it wherever the repo has
not decided sets `branch_suffix` in their own config. That gives up the last
mark: any `<word>/<name>` branch then reads as a worktree branch of type
`<word>`. It renames nothing on disk — the folders above are the layout, and
they keep their suffix — so every rule below holds unchanged, and the path is
the branch wherever the two suffixes agree, which is the default.

## Provisioning belongs to `wt`

A bare checkout is not usable: it has no gitignored developer config, no secrets, no
installed dependencies and no build. Each repo declares what a worktree needs in
`bin/worktree/worktree.conf`, and `wt new`, `wt setup` and `wt adopt` apply it. A
worktree made any other way starts broken, so other tools hand creation to `wt`, or
run `wt adopt` on what they made. The `bin/worktree/*.sh` scripts some repos still
carry are shims that call `wt`.

## Rules for anything that touches worktrees

1. **Find worktrees through git.** Use `git worktree list --porcelain`, `wt list` or
   `wt find`. The layout says where new worktrees go; existing ones can sit elsewhere
   (see the table below), so the shape of a path proves nothing.
2. **Ask `wt` for paths and branches.** From inside the repo, `wt path <work>` and
   `wt branch <work>`; `wt config --shell` for the repo's settings. Both take any
   name `wt list` prints for a worktree that exists — the work name, the branch or
   the path — or `.` for the one you are in, and answer for that worktree,
   whatever its type. `wt path` prints an
   absolute path; only when nothing exists is it where `wt new` would put the work.
   Scripts that rebuild the convention themselves are how tools drift apart.
3. **Create with `wt new`.** Its only stdout is the path:
   `path="$(wt new fix/login-crash)"`. Where devports is installed, `wt new` also
   says on stderr where the new worktree's dev servers will be reached, one
   `https://<name>.<domain>` line per app with a `domain:`; `--json` gives them as
   `addresses`. For a checkout another tool made, run
   `wt adopt <path> --relocate`. Claude Code's `WorktreeCreate` and `WorktreeRemove`
   hook events can be routed through `wt hook claude-create` and
   `wt hook claude-remove`, and T3 Code's through
   [`wt t3 enable`](#t3-codes-worktrees). Orca makes its own; its setup hook
   [runs `wt setup`](#orcas-worktrees).
4. **Remove with `wt remove`.** Deleting the folder or running `git worktree remove`
   leaves the branch behind with nothing deciding its fate. `wt remove` accepts a work
   name, branch, path or `.`; `--yes` skips the question, and without a terminal it
   never asks. Merged branches left without a worktree are for `wt sweep`.
   Orca's worktrees are Orca's to remove.
5. **Move with `wt migrate`.** The move is git's own, so uncommitted work goes with
   it, but anything holding the old absolute path does not follow: IDE projects,
   running dev servers, terminal sessions, Herdr and Superset workspaces. Reopen those
   at the new path. Like `wt new`, its only stdout is the final path.
6. **Leave a working session alone.** `wt remove` stops at a git lock whose holder is
   still running, and `wt migrate` stops when `claude agents` reports a session in the
   worktree. `--force` is for when you know that session is finished with it.
7. **Ask before `wt init`.** A repo without `bin/worktree/worktree.conf` is not set up
   for `wt`. `wt init` adds that file to the repo, which is the owner's decision.
8. **Rebase with `wt sync` first.** In a repo whose trunk has a `.wt-sync.yaml`,
   every rebase or restack goes through `wt sync`: onto trunk by default, and onto
   anything else (an integration branch, a release branch, another feature branch)
   with `--onto <ref>`; `--upstream <old base>` with it moves a layer off one branch
   onto another and replays its own commits only. `wt sync <work>` shows what would
   happen and changes nothing, `wt sync rebase <work>` does it, and
   `wt sync undo <work>` puts a run back. `wt up` is the same for the worktree you
   are in, only when it goes through without you. A stack held on one line is
   `wt sync rebase <work> --stack`, with `--autosquash` to fold its fixups in place (and `--onto <trunk>` to fold and move in one run),
   and `wt sync steps <work>` runs the steps a run left owed. A run left in the
   background is followed with `wt sync wait <work>`, which prints what it
   prints and exits with its code. `wt sync rebase` does
   every worktree the table calls ready except `recipe?`. Without a terminal, a run
   with nothing named rebases nothing unless `--yes` says so, and nothing is pushed
   without `--push` or `--yes`. `wt sync keep start`
   does the ready ones on a timer, leaving alone any worktree a session is in, and
   the table says when it last did. In a repo without the file, `wt up` still
   rebases what goes through conflict-free, and the rest is plain git. When
   `wt sync` cannot do what the case needs, that is an issue on anlindstrom/wt,
   not a quiet fallback to git.
9. **Clean up merged branches and their worktrees with `wt sweep`.** From the main
   checkout, `wt sweep` fetches origin, lists the local branches trunk already
   contains, and deletes them after one question (`--yes` for scripts; without a
   terminal it changes nothing). Each deleted branch is pinned under
   `refs/wt-swept/<run>/`, and `wt refs restore <run>` puts it back until
   `wt refs purge`. A merged branch whose worktree nothing is using —
   nothing uncommitted, no held lock, no agent session in it — goes with its
   worktree, the way `wt remove` takes it; the plan shows every directory that will
   go before asking. Any other worktree is kept, and its row says why: dirty, a
   session in it, a held lock, or a bisect or rebase that holds the branch.
   `--idle-for 24h` also keeps a worktree somebody used in the last day. It never
   deletes trunk or a long-lived branch. Don't bulk-delete with
   `git branch --merged | xargs git branch -D`: it compares with whatever the
   checkout has and takes long-lived branches with it.
10. **Find repositories with `wt repos`.** Anything that walks every repository
    reads `wt repos --paths` rather than globbing folders: it knows the person's
    roots (the `[roots]` table of their wt config, or `WT_ROOTS`), treats a root
    that is itself a repository as that one repository, skips `<repo>_wt/` folders
    and checkouts wt does not manage, and names each repository once. Commands
    that act across repositories take `--all`, `--roots <name>` or `--profile
    <name>` instead of a loop.

## Layouts `wt list` recognises

| Mark | Layout | What to do |
|---|---|---|
| none | `<repo>_wt/<type>_wt/<work>` | Nothing. |
| `s` | Superset's: `<repo>_wt/<repo>/<type>_wt/<work>` | Leave it where it is. Superset stores the absolute path of every workspace, so a move leaves its workspace pointing at nothing. `wt setup` provisions it in place. |
| `t` | T3 Code's: `<T3 worktrees directory>/<repo>/<folder>` | Leave it where it is. T3 stores the path on the thread that works there, so a move leaves the thread pointing at nothing. `wt setup` provisions it in place. |
| `o` | Orca's: `<Orca workspace directory>/<repo>/<workspace>` | Leave it to Orca. Orca stores the path on its workspace, and deletes the worktree and its branch itself: `wt sweep` keeps it, and `wt remove` and `wt migrate` warn first. `wt setup` provisions it in place. |
| `!` | Anything else: a legacy `../<repo>-<work>` checkout, one inside the repo, or plain `git worktree add` somewhere | `wt migrate <work, branch or path>` moves it into place and renames the branch to match. |

A worktree's name comes from its branch where the branch follows the
convention, and from its directory where it does not — which is the case for
every worktree on somebody else's branch, made by `wt checkout <branch>` or by
`wt pr checkout`. Those are at a canonical path and are marked as such; the
directory wt gave them is the name they go by in `wt list`, in completion and
as an argument to every command that takes one.

## Superset registers both ways

Superset's own workspaces reach wt through the project's setup step, which runs
`wt setup --source superset` in the workspace Superset built.

It goes the other way too, once you have opted in with `wt config set superset
true`: `wt new`, `wt checkout` and `wt pr checkout` hand the worktree they just
made to Superset,
so a worktree started from the shell shows up in the app beside the ones
started there. wt runs `superset ws create --local --project <id> --branch
<branch> --skip-branch-prefix`, which makes no checkout of its own — Superset
adopts the one git already has for that branch, at the path wt chose.

It is inactive unless everything is in place: the `superset` CLI on the PATH or
at `~/.superset/bin/superset`, the desktop app's host service running, and this
repository one of Superset's projects. wt never starts the host service and
never creates a project. A machine without Superset, and a repository Superset
does not track, are ordinary states and pass in silence; a Superset that is
there and would not answer is a line. `SUPERSET_REGISTER=on` is a repository
asking for registration, so under it every way the registration can stop is a
line, marked `!`, and `wt doctor` counts it as a problem. `wt doctor` names the
state whatever the mode. Registering the same branch twice is Superset's own
no-op, so nothing duplicates. A *new* workspace makes Superset run the
project's setup step, `wt setup --source superset`: a second, idempotent
provisioning pass on top of the one `wt new` did. That is why `--no-setup`
skips the registration too.

**Removal mirrors registration.** `wt remove` and `wt sweep`, plain or
`--move-to`, delete the worktree's workspace with `superset ws delete`.
Superset's delete force-removes whatever checkout is at the path it recorded,
so wt calls it only after the directory has left that path and git no longer
lists it. A Superset that is down or errs is one line and the removal stands.
`--keep-superset` leaves the workspace alone, and `wt restore` registers the
worktree again.

**The user switch is the master, and it is off by default.** `superset` in
`$XDG_CONFIG_HOME/wt/config.toml` (or `~/.config/wt/config.toml`) decides
whether wt runs the Superset CLI at all: with it false wt starts no subprocess
and says nothing, whatever a repository asks for. `worktree.conf` is committed,
and a committed file must not switch on a desktop integration for whoever
clones the repository.

With it on, a repository can still decline with `SUPERSET_REGISTER=off` in
`worktree.conf`, and one run can with `wt new --no-superset`. `wt config` prints
the resolution and which file decided it; `wt doctor` reports which of the three
states the machine is in.

## T3 Code's worktrees

T3 Code puts every worktree it makes under one directory for all repositories:
`worktreesDirectory` in `~/.t3/userdata/settings.json`, or `~/.t3/worktrees`
when that is empty (`$T3CODE_HOME` replaces `~/.t3`). Below it comes a folder
named after the repository's main checkout, then one per worktree. T3 picks the
path whoever makes the worktree, so the layout cannot be made wt's.

**`wt t3 enable` has T3 make them through wt.** T3 runs the command a project's
`t3.json` names under `worktreeLayout.create` in place of its own
`git worktree add`, from 0.1.12 on. The command is `wt hook t3-create`, and it
puts the checkout at T3's path on T3's branch. What wt adds:

- A new branch is cut as `wt new` cuts one: the base is fetched, and the newer
  of the local branch and origin's is taken. Local trunk is brought up too.
- The folder is out of Time Machine.
- A folder that went missing comes back provisioned, with the branch as it was.
- The base is noted under `branch.<name>.t3-merge-base`, where T3 looks for what
  to diff against and where to send a pull request. It notes that for its own
  worktrees and not for one a command made.

T3 runs the command only after a person has approved its exact text in the app,
per project and machine, and for an agent only from a thread in Full access.
Until then, and wherever `wt` is missing, T3 makes **no** worktree: it does not
fall back to its own. That is why `wt t3 enable` keeps `t3.json` out of git, in
`.git/info/exclude`, and why every machine needs its own `wt t3 enable`.
`git clean -x` in the main checkout deletes the file, and T3 then makes its own
worktrees again; `wt doctor` says which it is.

wt names no `worktreeLayout.remove`. T3 removes the checkout itself and keeps
the branch, which it needs to bring a thread back. `wt sweep` clears the merged
ones.

T3 still makes the worktree itself, without the command, for a pull request's
thread and for one that checks out a branch that exists. The setup script below
provisions those.

The folder is named after the temporary branch the worktree starts on,
`t3/<8 hex>`, as `t3-<8 hex>`. After the thread's first message T3 renames the
branch to `<branchNamePrefix>/<slug>` — set the prefix to `t3_wt` and the
branch has wt's shape, `t3_wt/fix-login-redirect` — but never the folder. A
thread launched with a branch of its own starts on that branch, in a folder
named after it with `/` turned to `-`. So `wt list` recognises these worktrees
by their directory alone and marks them `t`, on the temporary branch as well.
`wt doctor` passes them, `wt setup` provisions them in place, and `wt migrate`
warns before it moves one, because the thread keeps the old path.

T3 provisions its worktrees through wt, those it makes itself included, when its
settings carry a setup script that runs on worktree creation and waits for it:

```json
"defaultProjectScripts": [{
  "id": "wt-setup", "name": "wt setup", "icon": "configure",
  "command": "wt setup --source t3",
  "runOnWorktreeCreate": true, "async": false
}]
```

Only the global `defaultProjectScripts` and a project's entry in
`projectSettingsOverrides` are run: the `scripts` T3 saves on a project record
are not read, nor are those in `t3.json`. Its output shows in the thread, so
`wt hook t3-create` leaves a new worktree's provisioning to the global one when
that is `wt setup` and no project has scripts of its own, and provisions the
worktree itself when not.

T3 deletes worktrees on a schedule, on merge or when a thread is deleted only
when its worktree cleanup is turned on, which it is not until you do. A
worktree wt makes and a thread is then bound to, through `existing_worktree`,
stays in wt's layout.

`wt setup` notes the thread it runs in (`T3CODE_THREAD_ID`) in the worktree's own
git dir. T3 stops the agent of a thread nobody has written to for a while, and no
session is listed there from then on; `wt remove` and `wt sweep` therefore ask T3
about each thread noted (`t3 thread show <id> --json`) and leave the worktree of one
that is open and still works there, or that T3 could not be asked about. Settle the
thread to let the worktree go.
A worktree where the thread ran no `wt setup` has nothing noted: one made before wt
did this, a folder T3 built again after it was removed, one in a project whose own
setup script does not run it, and the checkouts of a project's other repositories.

## Orca's worktrees

Orca makes every worktree itself, fetching first and running
`git worktree add` from the repository's base ref. Unlike T3 Code it runs no
command in its place, so wt cannot make them; a worktree `wt new` made is,
to Orca, one made outside it, which it hides until told to show those. Each goes in a folder named after the
workspace, with `/` and anything else but letters, digits, `.`, `_` and `-`
turned to `-`, directly in Orca's directory for the repository:

- the repository's `worktreeBasePath`, relative to its main checkout when it
  is not absolute, or else
- the global `workspaceDir`, `~/orca/workspaces` until changed,

with a folder named after the main checkout in between while `nestWorkspaces`
is on, as it is until turned off: `~/orca/workspaces/<repo>/<workspace>`. A
worktree made before the directory was changed stays where it was, and Orca
and wt both still recognise it there. The branch is the workspace name, or the
one typed under **Advanced**, after a prefix that is the git user name unless
changed.

wt reads those settings read-only from Orca's state, a SQLite database in its
data directory (`~/Library/Application Support/orca` on macOS, `~/.config/orca`
on Linux), with the system's `sqlite3`. With no `profile-state.db-wal` beside
the database, the database holds everything and wt opens it immutable, which
writes nothing. With one, Orca is writing, and wt opens it read-only to see
the log; then, and only when `profile-state.db-shm` is missing, sqlite3
creates that file beside it. Where that read-only open fails, wt reads the
database immutable, without the log, and so may miss Orca's latest changes.
Where the state cannot be read at all, wt recognises the default directory
only. `wt doctor`, `wt sweep`, `wt remove` and `wt migrate` say when either
happened. Where Orca has never run, nothing is Orca's.

`wt list` marks these worktrees `o`, on whatever branch. `wt doctor` passes
them, `wt setup` provisions them in place, and `wt migrate` warns before it
moves one. **Orca deletes the worktree and its branch itself**, when the
workspace is deleted in Orca or by its cleanup rules, so neither `wt remove`
nor `wt sweep` is needed for them: `wt sweep` keeps a merged one and says Orca
removes it, and `wt remove` warns before it removes one; its `--dry-run
--json` plan names the tool in `holder`.

Orca runs a setup script in each new worktree, in a Setup terminal. The script in a committed `orca.yaml` is read
from the new worktree, so one kept out of git never reaches it; the local hook
in Orca's **Settings → Repository** is wt's route. Put this in it:

```sh
wt setup --source orca
```

With a local hook and no command source chosen, Orca runs the local hook
alone; **Run both** runs `orca.yaml`'s first, and **orca.yaml only** ignores
the local hook. Setup runs on creation unless the repository is set to ask or
to skip it. `wt doctor` reads these settings and says whether Orca runs
`wt setup` in each new worktree, and why not when it does not. `wt` must be on
the PATH Orca gives the Setup terminal: `~/.local/bin`, where the installer
puts it, always is.

## Pull requests come in through `gh`

`wt pr checkout <n>` makes the worktree and then runs `gh pr checkout` **inside
it**, never in the main checkout. wt creates the worktree detached and with no
files (`git worktree add --detach --no-checkout`), and gh switches it to the
pull request's own head branch, which populates the tree once rather than
twice. Provisioning then runs through the same step as `wt new`.

The branch is gh's to set up: for a pull request from a fork gh points
`branch.<name>.remote` and `.pushRemote` at the fork's URL, so a push from the
worktree updates the pull request. Nothing wt could do with `git worktree add`
alone would get that right. gh also renames a fork branch
that is called after trunk to `<owner>/<branch>`, and wt matches worktrees to
pull requests under both spellings, so a fork's `main` is never mistaken for
your own.

A merged pull request usually has no head branch left, so `gh pr checkout`
cannot find it. wt then fetches `refs/pull/<number>/head` into the branch
itself and says the branch has no upstream. Only for a pull request that is not
open: for an open one, a gh that fails is a failure.

The worktree is named `pr-<number>-<branch>`, under the type the head branch
suggests, unless the head branch already follows this repository's convention
— then it keeps its own type and name, and lands where `wt new` would have put
it. A gh that fails leaves nothing behind: the detached worktree is removed.

wt only ever reads GitHub. Nothing creates, merges, comments on or closes a
pull request, and wt stores no credentials — `gh auth login` is yours to run.
The integration needs `github = true` in your settings (the default), `gh` on
the PATH, a GitHub remote and gh logged in to its host. The first three are
checked before a command does anything; the login is not, because the real call
reports it and a `gh auth status` of its own would cost a process for an answer
wt is about to get anyway. `wt pr` says which of the four failed and
`wt doctor`, whose job is to report the state, checks all four explicitly.
`wt pr open` opens a worktree's pull request through `gh pr view --web`.

`wt pr checkout` with no number lists the open pull requests, the ones waiting
on your review first, and asks which. Without a terminal to pick in, the list
goes to stderr and wt asks for a number rather than choosing, so a script or an
agent never lands in a worktree it did not name.

The repository asked about is the one **gh** resolves as its base, not always
`origin`: `remote.<name>.gh-resolved` where `gh repo set-default` wrote one, and
otherwise gh's own ordering, `upstream` before `github` before `origin`. wt acts
on gh's answers — it fetches `refs/pull/<n>/head` from this remote and keys the
cache on it — so asking about a different repository than gh would is a bug
waiting to happen on any fork.

### Asking by branch

wt asks GitHub about **the branches its worktrees are on**, by name: one
`gh api graphql` carrying an aliased `pullRequests(headRefName:)` per branch,
all states, five per branch ordered by `UPDATED_AT`, fifty branches to a call.
A listing by recency could not answer this — in a repository with two hundred
open pull requests, a worktree on an older one simply showed nothing. Branch
names travel as GraphQL variables, never spliced into the query text.

Where a branch has more than one pull request, this repository's own beats a
fork's (a bare branch name here is this repository's branch), then an open one
beats a finished one, then the most recently updated.

The answers live in the main checkout's git dir (`wt-pr-cache.json`, beside the
keeper's state), one entry per branch with its own fetched-at, keyed on the
repository gh resolved. `wt list` and `wt status` read them; five minutes is how
long an answer about an open pull request stands. Only the branches the cache
cannot answer are fetched, so a branch made since the last listing does not wait
the five minutes out — and a branch that has no pull request is remembered as
such, or every listing would ask again. A file that is missing, stale, corrupt
or unwritable is simply a miss: `wt list` is never slower or less reliable for
having one, and `wt doctor` is where a cache nothing can write becomes visible.

`wt list --refresh` asks about them all again. The commands that write the file
are the ones that just read GitHub: `wt list` and `wt status` for the branches
they had to fetch, `wt pr open` and `wt sweep` for the branches they touch.
`wt pr list` and the checkout picker ask a different question and leave the file
alone. A `wt list` column served from the cache says how old the oldest answer
in it is, once that is a minute or more.

### What sweep reads it for

A squash or rebase merge rewrites the commits, so git sees the branch as
unmerged for ever. The pull request is what answers that, so sweep reads it:
every row that has one names it, and a worktree whose pull request landed is
swept.

```
Will be removed with its branch, 1 worktree:
  login-crash  fix_wt/login-crash  ~/src/repo_wt/fix_wt/login-crash  #34 merged on GitHub (squashed or rebased, so git cannot see it)

Merged, but kept:
  fix_wt/api-tidy  dirty; commit or discard the changes, then sweep again · #35 open
```

Landed is three things, all required — GitHub says **merged**, the pull
request's **base is trunk**, and the local branch is at **exactly** the commit
the pull request carried. A stacked pull request merged into its parent branch
is merged with nothing having reached trunk, and deleting that branch would
throw the work away; a commit made after the merge takes the branch off that
commit and keeps it. An answer with no base recorded is an unanswered question,
not a yes. Sweep's own checks come first, unchanged.

When GitHub rebased the branch before merging, the pull request carried the
rebased commits and the local branch still has the old ones, so the pull request
cannot vouch for it. `git cherry` can: when every commit on the branch is on trunk
as the same change, the branch counts as merged, in `wt remove` and in sweep for a
branch with a worktree or a gone upstream. A merge commit or an empty commit on
the branch keeps it, because git cherry cannot find either.

`wt remove` acts on the same fact, and reads it from the cache file rather than
from GitHub. It runs from git hooks, so it starts no process and makes no
network call — and it does not need to. A merge is permanent and the commit it
carried never moves again, so a recorded merge is not something the five-minute
TTL has any bearing on: that TTL is about how fresh the state of an *open* pull
request is. With nothing recorded for the branch, remove keeps the branch, as
it does without GitHub.

### Not applicable, and broken

Anything that touches an integration follows one rule. When the integration
cannot apply — switched off, the tool absent, this repository not on GitHub, no
login, this repository not a Superset project, not macOS — wt is **silent** and behaves
exactly as it does without the integration. When the integration is set up and
the thing it was supposed to do failed anyway, wt says so on **stderr**: stdout
and the exit code are untouched.

The two spell that line differently, because they answer different questions.
GitHub is asked in passing by commands whose subject is something else, so its
failure is one `wt: <what is missing>: <gh's line>` per command per integration,
through `Context.Warnf`. Superset is a step `wt new` carries out, so it reports
that step's outcome where it happens, one line per worktree: `-` for a remark,
`!` where `SUPERSET_REGISTER=on` asked for it, `✓` for a workspace that was
made. Time Machine is a step too, but it has only two things to say: `✓` for a
folder it excluded, and a tmutil that failed, which is one
`wt: <folder> is not excluded from Time Machine: <tmutil's line>` on stderr
whatever the command's own output is.

```
$ wt list
wt: no pull requests shown: gh api graphql did not answer within 2s
   WORK         BRANCH                PATH
   login-crash  fix_wt/login-crash    ~/src/repo_wt/fix_wt/login-crash
```

wt's own settings fail **closed**. A `~/.config/wt/config.toml` wt cannot parse
turns every integration off for that run and says so in one line: a file the
person wrote and wt cannot read is no licence to fall back to a default that
switches one on. A file that parses with one bad key keeps its good keys and the
line names the part being ignored. Either way the command runs and `wt doctor`
reports it as a problem. `wt sweep` and `wt refs sweep` are the exception: they
delete nothing while the file, or the `ref_*` key they read from it, cannot be
read, because the default lists would stand in for the ones you wrote.

```
$ wt list
wt: every integration is off for this run: /Users/you/.config/wt/config.toml: toml: line 2 (last key "superset"): expected value but found '\n' instead

$ wt list
wt: ignoring unknown key "githb" in /Users/you/.config/wt/config.toml (wt's settings are: superset github timemachine branch_suffix type_names ff_trunk ref_sweep_patterns ref_keep_patterns ref_sweep_age, and the [roots] and [profiles] tables)
```

`wt config set` refuses to edit a file it cannot parse; `wt config get` answers
with the value wt is acting on and puts the file's problem on stderr. Both
refuse an unknown key outright: that is input validation, not a file wt could
not read.

## Backup names

wt tells a deliberate backup from a transient safety copy by its name, so name a
copy for the purpose it serves.

| Name | Purpose | What wt does |
|---|---|---|
| `backup/<what>`, `backup/<date>/<what>`, `backup-*`, `*-backup`, e.g. `backup/2026-11-19/huge-redo` | a backup made on purpose at a moment worth keeping ("huge redo started here") | kept: `wt refs sweep` lists it and never selects it, `wt sweep` never deletes it (nor removes its worktree), and `wt sync --stack` layer discovery and `wt up` never move it |
| `safety/<branch>-pre-fold-<n>`, `safe/pre-rebase-<sha>`, `safe-*`, `safety-*`, `*-safe`, `*-safety` | a branch copy a tool takes before it rewrites history | swept once contained or old |
| `prefold/<branch>` (a tag) | the tip a fold started from | swept the same way |

`ref_keep_patterns` and `ref_sweep_patterns` in `wt config` change the lists;
a name both match is kept. Those four are the commands that keep them; `wt
remove` on the branch's worktree and `git branch -D` are yours to run. One
exception: `wt sync --stack --layer <backup>` names a backup on purpose, and
the run may move it; a `--layer` pattern never takes one.

## More

- `wt <command> --help`: every command, with worked examples.
- [README](../README.md): install, a tour, setting up a repository.
- [Configuration](configuration.md): `worktree.conf`, branch names, your own settings.
- [Removing a worktree](remove.md): what becomes of the branch, and every refusal.
- [JSON output](json.md): `--json`, for tools that drive wt.
- [The sync declaration](sync-declaration.md): `.wt-sync.yaml`, and what a `wt sync` run does with it.
- [Architecture](architecture.md): how the code is laid out, for changing wt.
