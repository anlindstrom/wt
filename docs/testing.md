# Testing wt

Run the tests that cover what you changed while you work, and the whole
check once before you hand the work back. The full check takes about 15
minutes on the shared Mac mini. The packages run side by side, most of their
tests run in parallel within them, and they build real git repositories;
the slowest are `internal/commands/synccmd` and `syncfix`. Run the suite
once, in the background, and keep working; never run it in a loop.

## Targets

| target | runs | wall time |
|---|---|---:|
| `make test-unit` | the packages whose tests build no git repository, with `-short` | about 8 s |
| `make test-fast` | `go test -short -timeout 20m ./...` | minutes |
| `make test` | `go test -timeout 30m ./...` | most of `make check` |
| `make test-race` | `make test` under the race detector, as CI runs it | slower than `make test` |
| `make bats` | builds `bin/wt`, then every `test/*.bats` | about 140 s |
| `make test-mod` | the wt mod's suite, `claude plugin test mods/wt` | about 2 s |
| `make lint` | `golangci-lint run`, then the checks that every skip has a reason and that docs/json.md and docs/architecture.md match the schemas and the imports | |
| `make check` | lint, test, bats and test-mod | about 15 minutes |

The `make check` time was measured on the Mac mini on 2026-12-24, without
test-mod; the suite itself drives the load past 50, so it is bound by
CPU, and a machine with fewer cores gains less from the parallel tests. The
other times are older. Several full runs at once can pass the 30 minute
timeout.

The tests are written against git 2.56 (Homebrew's; `gittest.MinGit`). Apple's
git 2.54 checks and replays some rebases differently, and two tests,
`TestEachCommitTipsDoesNotCheckALayerTheTargetAlreadyCarries` and
`TestFoldOfAStackEndToEnd`, call `gittest.Need(t, "2.56")` and fail with the
version they found: put `/opt/homebrew/bin` first on the PATH. A new test that
depends on a newer git's behaviour does the same.

With `WT_FLEET_NAMES` set to a comma-separated list of private names, the
`cmd/wt` tests also fail on every tracked file, file path, help text or commit
not yet on origin/main that holds one, and say where without printing the name.
CI and the offloaded check do not set it: the list belongs on the machine that
knows the names, so run it there before a push:

    WT_FLEET_NAMES=... go test -count=1 ./cmd/wt -run 'FleetName|IllustrativeNames'

`make test-unit` covers the packages `UNIT` lists in the Makefile.
internal/git, internal/github and internal/reposel are not in it: their
tests build real git repositories.

## On the Mac mini

Anything that runs for minutes, the whole check above all, goes to the Mac
mini through offload, so its load and its temporary repositories stay off
the Mac being worked at. `.offload.toml` names the commands:

| command | runs |
|---|---|
| `offload run check` | `make lint test bats`: `make check` without test-mod, which needs claude |
| `offload run test -- <packages and flags>` | `go test`, `./...` with no words: `offload run test -- ./internal/wtsync -run 'Fold'` |
| `offload run test-fast` | `make test-fast` |
| `offload run lint`, `offload run bats` | the one target |

`offload run` sends the worktree as it is, uncommitted changes included, and
prints the job id first. Wait with `offload wait <job>` as a background
command; its exit code is the job's. The heavy commands take the host's one
heavy slot, so suites from several worktrees queue rather than run at once.
A package run with `-run` takes seconds here and needs no offload.

## On GitHub

| workflow | when | runs |
|---|---|---|
| `ci.yml` | every pull request and push to main | on Linux: the Go suite with `-race` in four jobs, lint, bats and the mod suite |
| `macos.yml` | every pull request | one job: every Go package but `synccmd` and `syncfix`, with `-race` |
| `macos.yml` | nightly, and by hand | the whole Go suite with `-race`, in three parts: `synccmd`, `syncfix` and the rest |

A release waits for `ci.yml` alone ([Releasing](releasing.md)), and GitHub
often has no Mac for a job. So what gates macOS is the full check on a Mac
before each merge, `offload run check` above. That runs without `-race`, and
it is the only run of the bats tests on macOS.

A night runs nothing when main's commit already had all three parts finish,
passed or failed. Its run is green with the `full` job skipped, which says
nothing about the suite: the result is that of the last run that has the parts.

GitHub sends the notice of a red nightly run to whoever last changed the cron
line in `macos.yml`, if their notifications for Actions are on. Open the run:

- A job cancelled with "not acquired by Runner" got no Mac and ran no test.
  The next night runs all three parts again; `gh workflow run macos.yml` runs
  them now.
- A failed test or a time limit is on main: fix it as any failure on main. Once
  all three parts have finished, no later night runs that commit again.
  `gh run rerun <run> --failed` tells a failure that comes and goes from one
  that stays.

GitHub turns a schedule off after 60 days without activity in the repository;
`gh workflow enable macos.yml` turns it on again.

## What to run when

| you changed | run |
|---|---|
| a comment, docs, whats-new, wording only | nothing, or `go vet ./...` |
| one test or one function | `go test ./internal/<pkg> -run 'TestName$' -count=1` |
| internal/config, find, naming, about, quarantine, refpins, superset, timemachine, github, git, repo, reposel, jsonout or gittest | `go test ./internal/<pkg>/...`; each is under 50 s, most under 5 s |
| internal/wtsync | `go test ./internal/wtsync -run '<Area>'` first, then the whole package once (about 110 s) |
| internal/agents | `go test ./internal/agents` (a few seconds); some of its tests read the real process table |
| internal/commands/syncrun | `go test ./internal/commands/syncfix ./internal/commands/synccmd -run 'Push\|OwnRemote\|FastForward\|Finish'`: syncrun's behaviour is tested from those two packages, so `go test ./internal/commands/syncrun` alone covers almost nothing |
| goroutines, locks, signals or anything shared between them | `make test-race` once, in the background: CI runs the suite with `-race` and `make check` does not |
| internal/commands, one command family | `go test ./internal/commands/<pkg> -run '<Family>'`, see the examples below; the whole `./internal/commands/...` once before you finish, on the mini |
| a package-level hook variable or `Context` | `./internal/commands/...` once: the hooks live in kit (`FindGitHub`, `FindTmutil`, `MachineAgents`), supersetws (`Probe`, `HostCommand`) and session (`SessionsDeadline`); `testkit.Main` sets kit's, every TestMain the rest, and serial tests swap them, see "Parallel tests" |
| the `--json` shape or `schema/*.json` | the schema test and the JSON tests, see the examples below, and update docs/json.md in the same commit |
| cmd/wt flags, help text, completion | `go test ./cmd/wt -run` the family; the whole package takes about a minute |
| mods/wt | `make test-mod`; a change to its fixtures also `go test ./internal/commands/testkit -run Mod` |
| shell/, install.sh, stdout, stderr or exit codes | `make build && scripts/bats.sh test/<file>.bats`, the one file |
| before handing the work back | `offload run check` once, waited on in the background (see "On the Mac mini"); after a fix, run the touched family only |

The command packages, and what each holds:

| package | holds |
|---|---|
| `internal/commands` | wt list and wt status, and the tests that cross packages |
| `internal/commands/kit` | `Context`, Open/Locate, runs across repositories (`Bulk`, `AcrossRepos`) and the one question they ask, GitHub glue and its cache, the Time Machine exclusion, tables, the signal watch |
| `internal/commands/testkit` | fixtures and fakes the tests share; `testkit.Main` is the TestMain of every command package but kit |
| `internal/commands/session` | wt session, wt attach |
| `internal/commands/provision` | wt new, checkout, setup, init, config, port, hook t3-create |
| `internal/commands/supersetws` | registering a worktree as a Superset workspace, and deleting that workspace once wt removes the worktree |
| `internal/commands/retire` | wt remove, wt sweep: they make quarantines and pin the branches they delete |
| `internal/commands/quarantinecmd` | wt restore, wt purge: they end a quarantine; the store is `internal/quarantine` |
| `internal/commands/refs` | wt refs sweep, swept, restore and purge; the pin store under `refs/wt-swept/` is `internal/refpins` |
| `internal/commands/syncrun` | what a sync run is made of: local trunk's fast-forward, own remotes, push, the idle-session check, finishing a rebase, the run's journal, what a signal says about a rebase in flight |
| `internal/commands/synccmd` | wt sync, wt up, wt sync rebase, push-to, doctor |
| `internal/commands/syncfix` | wt sync resume, wt sync undo |
| `internal/commands/synckeep` | wt sync keep; `keepstate` beneath it holds the keeper's state, lock and launchd job |
| `internal/commands/admin` | wt doctor, migrate, adopt, pr, hook claude-*, repos, t3 |

The `<pkg>test` packages (provisiontest, retiretest, refstest,
quarantinecmdtest, synccmdtest) hold the fixtures of one family for the
tests of other packages.

Examples of the -run patterns:

```
go test ./internal/commands/refs -run 'Refs|Pins|Token|Unique|NilJournals'
go test ./internal/commands/quarantinecmd -run 'Restore|Purge|Quarantine'
go test ./internal/commands/synccmd -run 'Sync|Up|Push|FastForward|Handover|Plan'
go test ./internal/commands/syncfix -run 'Resume|Undo'
go test ./internal/commands/synckeep -run 'Keep'
go test ./internal/commands/retire -run 'Remove|Sweep|Quarantine|Apply'
go test ./schema ./internal/commands/... -run 'JSON|Schema|Matches'
```

-run picks tests by name, not by file, so a pattern misses the few
tests of a family whose names say something else. Name the package: a
-run pattern against the wrong one selects no tests, and go test then
prints `ok` with `[no tests to run]`, which looks like a pass. The run of
`./internal/commands/...` before you finish covers the rest.

## JSON output

A test of a `--json` output passes it to `testkit.ValidateJSON`, usually
through the family's helper (`retiretest.RemoveJSON`,
`synccmdtest.DecodeSyncRun`, `provisiontest.NewPlanOf`). It validates the
output against the schema in `schema/` with every listed object closed:
a key the schema does not declare fails the test, at any depth. A field
added to the output therefore needs its schema property, the docs/json.md
row and an x-version minor in the same commit. The shipped schemas stay
open; only the test closes them.

Each command package's `json_lists_test.go` names its output objects and the
list fields a schema lets be null. Every other list in them is a
`jsonout.List`, which prints `[]` when nil. Add a new output object there.

The wt mod's tests (mods/wt/tests) answer it with wt output kept in
`mods/wt/tests/fixtures/<schema>.ts`, each `export default` and the JSON,
because a mod can import only code. `TestTheModsFixturesMatchTheirSchemas`
in internal/commands/testkit validates every one against its current
schema, so a JSON change that breaks the mod's input fails `go test`; bring
the fixture up to the new schema in the same commit.

## A command that changes nothing

A test whose name says a look, a plan, a `--dry-run` or a refusal changed
nothing compares the whole repository, not the places it thought of:
`testkit.RepoState` before and after, and `testkit.StateDiff` for the
message. It holds every ref, each worktree's index entries and files, and
every file of the git directories: HEAD, config, the reflogs, a lock, the
`wt-*` state. `testkit.SyncState` is the same less what a `wt sync` look or a
refused run may leave: the objects of the rebase it replayed, and
`FETCH_HEAD`. A run fast-forwards local trunk before it looks at a worktree,
so a test of a refusal starts with local trunk level.

## Bats

`test/helpers.bash` keeps the bats tests off the machine running them, as
`gittest.Isolate` does for the Go tests: HOME, XDG_CONFIG_HOME and git's
global config are the run's own (with an identity to commit as), git reads
no system config and no GIT_ variable from the environment, WT_ROOTS and
CODEX_HOME are unset, and no claude and no tmutil are on the PATH. Go's
caches stay where they were. Every `test/*.bats` loads it; a test that wants
a claude or a tmutil puts its own fake first on the PATH, and one that wants its own git config sets
GIT_CONFIG_GLOBAL in its setup. CI runs bats through `scripts/bats.sh`, under
the same deadline as `make bats`.

## Parallel tests

A test that calls `t.Parallel()` runs beside the other parallel tests of
its package, and Go starts them only once every serial test of that
package has finished. Most tests in the command packages, internal/wtsync,
internal/repo, internal/github and internal/superset are parallel: each
builds its own repositories under `t.TempDir()`. HOME and XDG_CONFIG_HOME
are set once per test binary and shared, so a parallel test does not write
under them; `testkit.UserConfigIn` makes a test serial.

A test that touches what the whole test binary shares cannot be parallel
there. When it is slow, a second or more, it runs in a process of its own:
its first statement is

```go
// In its own process: <why>
if gittest.OwnProcess(t) {
	return
}
```

The test binary then runs again for that one test, beside the package's
parallel tests, and in that process the test is alone: it may call
`t.Setenv` or `t.Chdir`, swap a hook, or signal what it started. A fast one
stays serial, and its first line says why, as `// Not parallel: <why>`. Either
way the reason is one of these:

- `t.Setenv` or `t.Chdir`, which Go refuses in a parallel test: a fake
  `git`, `claude`, `superset` or `tmutil` on the PATH, HOME, XDG_CONFIG_HOME,
  CODEX_HOME, TMPDIR;
- a package-level variable that other tests read, for example
  `kit.MachineAgents`, `retire`'s `vanishWait`,
  `supersetws.Probe` and `HostCommand`, provision's
  `cloneDir` and `cloneOneFile`, `synccmd`'s `assessWorkers`,
  superset's `readDeadline`, agents' process listers and `Deadline`;
- signals: `git.Interrupt` signals the process groups `RunBounded` is
  waiting on and parks, for as long as the process lives, whatever would
  change something after it, so a test that calls it runs through
  `gittest.OwnProcess`; `syncrun.OnInterrupt` removes every temporary
  directory wtsync has open, and a few tests send a signal to the test
  process itself; a test that only re-runs itself through
  `testkit.InterruptedChild` shares nothing with that child and is parallel;
- the registries of the locks held and the interrupt journal, which belong
  to the process;
- a wall-clock bound that a loaded machine can break: such a test stays
  serial, since a process of its own is under the same load. A bound far
  above the wait it times, as the script hang tests' `hangBound` is, does
  not make a test serial.

Every serial test of a package finishes before its first parallel test
starts, so a signal from a serial test never reaches a parallel test's git.
Keep it that way: a test that calls `git.Interrupt`, signals the test process
or swaps a hook does not call `t.Parallel()` itself; it is serial, or
`gittest.OwnProcess` runs it. A test that signals only processes of its own,
found in a directory of its own, as the `--reap` tests do, can be parallel.

## Fixtures built once

A fixture many tests build the same way is built once in a test binary and
copied for each test: `gittest.Template` runs the build the first time a key
is asked for, in directories it keeps, and gives every test a copy with git's
recorded paths pointing into it and each checkout's index refreshed. The
stack and fold lines (`synccmdtest.StackLine`, `FoldLine`, and
`CheckedLine` on top of the first), `provisiontest.RunFixture`,
`synccmdtest.NewTrunkFixture`, `testkit.SweepRepo` and `BackupsRepo`, and
synccmd's pushed and mapped lines are templates. Where several tests start
from what the same runs left, that is a template too, so a test of the later
push does not repeat them. `synccmdtest.LineTemplate` makes one of any line.

A build leaves no process running, registers no cleanup and commits no path
of its directories. A fixture whose declaration names a path of the test, as
a line with a check log does, is built for that test alone: given a key that
names a path under the temporary directory, `gittest.Template` builds in the
test's own directories and keeps nothing. A check that logs what it ran
writes into the git common directory (`synccmdtest.CheckLog`), so its line
stays a template; a targets look replays in a scratch repository with a git
directory of its own, so a line it looks at logs to a path of the test
(`synccmdtest.MoveLineForLook`). `SignatureLine` is not a template.

A test's own fakes go with the call, not into a package variable:

- `testkit.FakeGitHub(t, ctx, …)` and `testkit.StubGitHub(ctx, …)` set
  `ctx.GitHubFake`;
- `provisiontest.FakeSuperset`, `Stub` and `SupersetAt` set
  `ctx.SupersetFake`;
- `testkit.ListedSessions(ctx, …)`, `ClaudeLists(ctx, …)` and
  `retire.RealProcesses(ctx)` set `ctx.Agents`, the sessions and processes
  the context sees; `testkit.AgentsOf(ctx)` is that struct, for any other
  field, as a failing listing;
- `testkit.CrashAt(point)`, or any `quarantine.Hooks` (a failing config
  write of a restore among them), goes in the `QuarantineHooks` field of
  the remove, sweep, restore or purge options, and what a removal does
  after its last look at the checkout, or between a branch's ref and its
  config, in `RemoveOptions.AfterFinalCheck` and `AfterRefDeleted`; a sweep
  takes the second as `SweepOptions.AfterRefDeleted`.
- the platform, the home directory and the launchctl the keeper sees go
  in `ctx.Machine` (`kit.Machine`), and the `--all` commands of wt sync
  keep take the machine they open each repository on: a zero field is
  the machine's own, so no test sets HOME or PATH for them.
- the roots `kit.Find` scans go in `ctx.Roots`, so `wt attach` finds a
  test's own fixture without WT_ROOTS; a command across repositories
  (`--all`) still reads WT_ROOTS, and its test is serial;
- a docker that answers, for a step that declares `needs: [docker]`, goes in
  the run's options as `Probes` (`synccmdtest.DockerUp()`, already in
  `synccmdtest.NoAgents()` and `syncfix`'s `noResumeAgents`); `DockerDown()`
  is the one that fails. A wt run in a child process takes its docker from the
  child's own PATH: `synccmdtest.WriteFakeDocker(t, dir)` and `cmd.Env`, as
  cmd/wt's sync-wait tests do;
- the claude `wt session stop` runs goes in the session env's `claude`
  (`fakeClaudeStop`), not on the PATH;
- a keeper pass turns commit signing off with `git.NeverSign`, on the
  gits it starts rather than in the process environment; it is only ever
  turned on, and no test depends on a signed commit, so keeper passes run
  side by side.

The package variables behind them (`kit.FindGitHub`, `kit.FindTmutil`,
`kit.MachineAgents`, `supersetws.Probe`) are set once, in each
package's TestMain: `testkit.Main` sets kit's three, to no gh, no tmutil, no
session and no process, and kit's own TestMain repeats it. No test runs the
real tmutil. Only serial tests swap
them, as `provisiontest.SupersetSaying` and `StaleSuperset` swap
`supersetws.Probe`, and `testkit.FakeTmutil` puts a fake tmutil first on the
PATH, the real lookup back in `kit.FindTmutil` and `darwin` in the
context's `Machine`, and parallel tests only read them. A command that opens a
context of its own, as `--all` does for each repository, does not see the
fakes on the test's context; `testkit.MachineClaudeLists` swaps
`kit.MachineAgents`' claude for such a test, which is then serial.

Only the tests of process detection read the real process table:
`testkit.FakeClaude`, which leaves out the session running the test, and
`retire.RealProcesses`. `testkit.Main` gives ps a minute, `agents.Deadline`,
where wt gives it 10 s: a machine running several suites at once has taken
longer than that to start it.

A new test calls `t.Parallel()` first, unless one of the reasons above
applies; then it starts with `gittest.OwnProcess`, or stays serial when it
is fast.

## Time per package

Wall time of each package in one `go test -count=1 ./...` run, measured on
the Mac mini (12 cores) on 2026-12-10 while other sessions' jobs shared it
(load 1.5 per core and more), so a quiet machine is faster. "serial" is the
part spent before the first parallel test started.

| package | s | serial | note |
|---|---:|---:|---|
| internal/commands/synccmd | 377 | 4 | the stack and fold tests run wt on real repositories; alone, 208 s |
| internal/commands/syncfix | 285 | 0 | the same |
| internal/wtsync | 144 | 40 | the serial part waits out real timeouts |
| internal/commands/retire | 119 | 49 | the --reap tests, serial in this run, scan the machine's process table |
| cmd/wt | 117 | 19 | the sync-wait and layerless tests build a wt binary (`go build`) once and run it in child processes |
| internal/commands/quarantinecmd | 79 | 4 | wt restore and wt purge, stopped at every step |
| internal/commands/provision | 49 | 36 | |
| internal/commands/admin | 35 | 20 | |
| internal/commands | 32 | 3 | wt list and status, and tests across packages |
| internal/commands/refs | 30 | 14 | one test times the plan against a wall-clock bound |
| internal/commands/synckeep | 20 | 2 | |
| internal/repo | 13 | 0 | |
| internal/superset | 8 | 8 | about 4 s of it is real deadlines |
| everything else | under 12 each | | most build no git repository |

The whole `go test ./...` took 6 min 18 s in that run and 11 min 7 s with
`-race`; the suite has grown since.

Go runs the packages side by side, so the suite takes about as long as
the slowest package, and with every core busy a package takes longer in the
suite than alone. The time is git: a sync test spawns about 320 git
processes on average, the slowest 1,000 to 2,900, at about 6 ms each, and
nearly all of them are wt's own, since a fixture is copied and not built.
A slow test gets faster when wt asks git less, not when the test is
rewritten.

## What -short skips

A test that is too slow for the working loop starts with

```go
if testing.Short() {
	t.Skip("waits out a real deadline")
}
```

and `make test-fast` leaves it out. `make test` and `make check` still
run it. The guarded tests are:

- the loops that stop a restore, a removal, a purge or a sync at every
  step and run it again over real repositories;
- TestRefsPlanTime, which builds 300 commits and 150 refs to time the
  plan;
- the slowest of the tests that wait out a real deadline, kill a process
  that does not answer, or interrupt a run with a signal; not every one
  is guarded;
- the slow tests, a second or more, which build an origin, clones,
  worktrees and stacks, in the packages refs, purge, synccmd, syncfix,
  synckeep, admin and internal/commands (the own_remote, push_to,
  sync_push, sync_run, sync_resume and sync_undo files among them;
  `grep -rln testing.Short --include='*_test.go' internal/commands`
  lists the files). One test each of sync undo, sync resume, sync
  push-to and own-remote stays in, so -short still runs those commands:
  TestSyncUndoJSONReportsWhatItPutBack,
  TestSyncResumeJSONReportsTheFinishedRebase,
  TestSyncPushToRecordsSaysAndForgets and
  TestUpRefusesWhenTheFastForwardItselfFails.

internal/wtsync keeps its push and undo tests under -short: they guard
against pushing over someone's commit and against losing one, and the
package is not the slowest one anyway.

`grep -rn -B1 'testing.Short' --include='*_test.go' .` lists them. They
were about 440 s of the old single internal/commands package and 22 s of
internal/wtsync. Even without them the command packages have several
hundred tests left that each build a repository, so `make test-fast`
still takes minutes; `make test-unit` is the loop that finishes in
seconds.

Guard a new test the same way when it waits on a clock, or when it
builds an origin or a stack and you would not want it in a loop.
