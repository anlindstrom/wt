# Review instructions

wt moves branches, deletes worktrees and pushes, often with nobody watching. A bug here is
not a wrong label. It is a commit nobody can find, a file git never had, or a push over
someone's work. Review it that way: what can be lost, who is told, and does the way back
work.

`AGENTS.md` holds the rules and `docs/architecture.md` the safety model. Read both first.
This file says what to flag, how hard, how to show it, and what to leave alone.

## What Important means here

Reserve 🔴 Important for a change that would do one of these:

- **Lose work.** A commit no ref holds, a file overwritten or deleted without being named, a
  stash dropped, a remote branch pushed over. Commits that survive only in the reflog count
  as lost.
- **Act on the wrong thing.** The wrong worktree, branch, tag or repository is read, judged,
  moved or removed.
- **Promise what does not happen.** A plan, a look or a `--dry-run` says one thing and the
  run does another; or a run says nothing is left to do when something is.
- **Leave no way back.** A run stopped at some point can be neither resumed nor undone from
  what it wrote.
- **Run code from the wrong place.** Commands from a declaration that is not trunk's, or a
  value from a branch, a pull request or a config file read as a git option or by a shell.
- **Break a reader of `--json`** without a new major.
- **Publish something private.** `AGENTS.md`, "This repository is public". Look in fixtures,
  comments, `whats-new.md`, commit messages and the pull request text. A secret printed to
  the terminal or a log counts.

Everything else is 🟡 Nit at most: naming, structure, wording, a slow path.

## Cap the nits

At most five Nits per review, three when there is an Important finding.

## Evidence bar

- Give the state and the command: which refs, files and worktrees exist, what is typed, what
  is gone or wrong afterwards. A throwaway repository with a bare origin shows most of it in
  ten lines of shell. "This might race" without that is not a finding.
- For a race, name the two processes and the exact window. Real ones here: someone
  committing in a worktree while a step runs in it, two wt runs, a fetch in another
  terminal. A window that ends in a refusal is not a defect.
- For an interrupted run, name the last thing written before the stop, and what `resume`,
  `undo`, `wt sync steps` and `wt sync doctor` say afterwards.
- For a look that differs from its run, show both outputs.
- Check the recorded decisions before you call something a bug: `docs/architecture.md`
  ("The safety model"), `docs/remove.md`, `docs/sync-declaration.md`,
  `docs/worktree-conventions.md`. To challenge one, name it and say why it is wrong.

## Always check

### What git is asked

- **Full ref names.** A name passed to git to be resolved is `refs/heads/<branch>` or
  `refs/remotes/origin/<trunk>`; short names are for printing. Read branch names with
  `%(refname:lstrip=2)`, not `refname:short`. Otherwise a tag or a local branch named
  `origin/main`, or a tag with a branch's name, is read in its place:
  `test/ref_names.bats` runs the commands in a repository that has them.
- **The right repository.** A git command wt runs for worktree B must not answer for
  worktree A.
- **Names that look like options.** A branch, tag, path or `--base` value may start with
  `-`. It is resolved to an object id first, refused, or comes after `--`.
- **Failure is not absence.** "Git could not say" and "there is none" are two answers. An
  error turned into an empty list, a false or a nil is Important where a deletion, a move or
  a push follows from it.

### Worktrees that another tool owns

T3 Code, Orca and Superset store a worktree's path. T3 Code makes a missing one again by its branch
name.

- **Rebuilt from trunk.** A removal, rename or move after which the owning tool would make
  the folder again without its commits is Important. Show it: create through
  `wt hook t3-create`, commit, run the command under review, call the hook again with no
  base, and look for the commit.
- **An owner that is only idle.** No live process does not mean nobody works there. A change
  that removes or moves such a worktree says what it knows about the owner, and what it
  could not ask.
- **Works without the tool.** A variable, setting or command of another tool may be missing
  or renamed in its next version. wt then does what it does for a plain worktree, and says
  it could not ask. It never refuses for that alone.
- `wt setup` may run twice in one worktree, and in one that `wt new` made.
- A new use of another tool's files names what it reads, whether that is documented there,
  and since which version.

### What can be lost

- **"Clean" covers what the command destroys.** A reset, a removal or a purge looks for
  everything it can overwrite or delete, not only for what `git status` prints.
- **What is still owed is state.** The first safety rule of `AGENTS.md` covers steps still to
  run and pushes still to make too. A list of what is owed is never replaced by an empty one
  because a pass ended early.
- **Check that nobody moved it.** After anything that takes time (a step, a build, a
  question), compare the tip with the one expected. Never take whatever HEAD now is for wt's
  own result.
- **Pushes are leased** on a value read before anything moved, and go to the endpoint read
  with it.

### What the person is told

- A refusal says what stopped it and what to type next, and that command works in the state
  the person is in. Try it, also in a repository with no `.wt-sync.yaml`, no origin or no
  commits.
- A run that touches another worktree than the one named is announced by the look too.
- A new flag, verb or message uses words the reader has met. If it needs a term from
  `docs/sync-declaration.md`, it links there or explains the term in the same sentence.
- stdout holds the path or the JSON, stderr the talk. With `--json`, a failure is an object
  too.

### Tests

- A fix for lost work comes with a test that fails without it. Say so if you could not see
  it fail.
- A test named for "changes nothing" compares `testkit.RepoState`, not one ref.
- Flag a test that asserts only on wording, or only on what its own fake returns.

### New surface

`wt sync` is more than half of the code. For a new verb, flag, record or JSON field, ask
which existing one could carry it. A new durable record needs a reason why no present one
fits, plus its reader in resume, undo and doctor. Say it as one Nit, or as Important when
two records can now disagree about the same run.

## Leave alone

- **The length of a refusal check.** Repeated reads before and after a question, and again
  under the lock, are the design.
- **No `context.Context` through the commands.** Cancelling is process-wide, through
  `git.Interrupt`; a context only bounds one call of another tool.
- **Exact names for commands that change or delete.** Do not suggest fuzzy matching there.
- **A test suite that takes minutes.** It runs real git on purpose. Do not ask for mocks.
- **The linter exclusions in `.golangci.yml`.** Each carries its reason.
- **Theoretical races between two people on one machine.** wt is a tool for one account.
- **Style that `golangci-lint` accepts**, and the generated tables in `docs/json.md` and
  `docs/architecture.md`.
- **Readers of records from before v0.21.0**, until the release `wt doctor` names as the
  last to read them.
