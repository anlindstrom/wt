// Package wtsync keeps worktrees rebased on trunk: it reads a repository's
// declaration of its conflict shapes, resolves those shapes deterministically,
// and simulates a rebase before anything is touched (an autosquash fold's
// stops are the exception: a run says it does not simulate them).
//
// # Module map
//
// The package is flat, but its files fall into six parts. Each part lists
// its files and what they own; the command layer (internal/commands/synccmd,
// syncrun, syncfix, synckeep, syncwait) enters each part through the exports
// named under "Used from outside": the main entry points, not every export
// the command layer calls.
//
// # 1. Declaration and strategies
//
// What .wt-sync.yaml says and how each named strategy resolves a conflict.
//
//   - config.go: Config, Rule, Deferred, Parse, LoadFromTrunk, LoadFromRef,
//     MatchGlob; the declaration read from trunk, its steps, and when a
//     deferred one is due (Deferred.isDue) for the run and for RewriteDue.
//     (--layer patterns are not declared: ReadLine and CheckLayerPatterns in
//     stack_line.go take them.)
//   - strategy.go: the Strategy interface and kinds, the one table of the
//     strategies a rule may name (what it must say, how to build it).
//   - bullet_union.go, list_union.go, owned_line.go, openapi.go, script.go,
//     take_trunk.go: one strategy each.
//   - lift.go, rules.go: the version rules: a version bump carried over a
//     conflict, and lifted after a clean merge where no strategy ran
//     (replay.go calls it), and the value rules they use.
//   - merge3.go, conflict.go, resolve.go: the three-way merge the strategies
//     share, Conflict (the three blobs), Refusal and Resolution (the answer).
//
// Used from outside: Config, ConfigFile, ErrUndeclared, LoadFromTrunk,
// LoadFromRef, Deferred, MatchGlob.
//
// # 2. Simulation and assessment
//
// What a rebase would do, worked out in the object store with nothing of the
// user's touched, and the class a worktree falls in.
//
//   - replay.go, simtree.go, stages.go: SimulateRebase and its plumbing: each
//     commit merged with merge-tree, resolved paths written into a tree.
//   - triage.go: Assess, AssessOwn, AssessTo, Assessment and Class.
//   - target.go: Target, what a rebase is assessed against and replayed onto.
//   - landing.go, emptied.go: what landed on trunk, and the commits a rebase
//     drops (Dropped, ReplayPlan, ReportReplay).
//   - context.go: ContextGap, a fixup hunk whose context a later commit adds.
//   - move.go: PlanMoves, a move! commit's part resolved, built and its fold
//     replayed before the run; KeepMoves and KeptMoves, the part's kept ref.
//   - move_onto.go: PlanMovesOnto, the same onto another commit, held to the
//     line replayed there without the moves, which TreeGuard holds it to again.
//   - movelines.go: LineRange, the hunks of a source's change a Move-Lines
//     range takes and what the source keeps.
//   - fold_plan.go: PlanFold, what a line refuses a fold for, in the order a
//     look and a run both say it.
//
// Used from outside: AssessOwn, AssessTo, Assessment, Target,
// FileOutcome, KeyGroup, KeyCounts, LandingList, Dropped, ReplayPlan,
// AnalyseFixups, GapsAt, BehindAhead, PlanMoves, PlanMovesOnto, HasMoves, PartMove, MoveName, LineRange,
// ParseLineRange, MoveWhat, PlanFold, FoldPlan.
//
// # 3. Rebase driver
//
// The run itself. One unexported driver value carries a run; its methods sit
// in several files, one phase each.
//
//   - rebase.go: Preflight, Rebase and Resume; the driver's loop (drive), a
//     stop's lift (liftStop), finish, handover and restore, and
//     VerifyFinished.
//   - todo.go: todoPlan, what the run does to the sequencer's list.
//     todo_edit.go does it (todoPlan.applyTo), and takes the run's stops out
//     again (withoutStops). todo_git.go has git take the list: at the start
//     (startEdited), in a resume (editRestOfTodo) and where the run lets go of the
//     rebase (StripStops).
//   - each_commit.go: the each_commit checks, planned onto commits, run at
//     them, and what a failed or missing one leaves unchecked.
//   - check_calls.go: which commits call for a check and what is checked at a
//     fold target, a source and a layer's end, for the driver and RewriteDue.
//   - fold.go: the per-layer steps and the fold in place of a stack held on
//     one line (layerSteps, foldInto, restoreLayers).
//   - layer_end.go, layer_steps_pending.go: what a layer end and a layer's steps
//     record before the rebase goes on, and what a resume reads back
//     (noteLayerEnd, resumeLayersInRebase, undoLayerSteps).
//   - line_look.go: LookAtChecks, the run replayed in a scratch repository to
//     report every stop, and what it does differently from a run (checkLook);
//     look_scratch.go makes the repository, look_snapshot.go keeps the checkout
//     a failed step is undone from.
//   - edit.go, edit_conflicts.go, edit_replay.go: the stop of a --stack
//     --edit run and the plumbing that reads and replays across it.
//   - sequencer.go: what git's own files in the worktree say of a rebase in
//     progress: its lists, what it rewrote, where it is (RebaseProgress) and
//     what it was started with (ReadRebaseTarget).
//   - stage.go: StagedConflicts, read from the index, and Apply.
//   - defer.go, needs.go: which deferred steps are due (StepsAfter) and the
//     needs that can make one unavailable.
//   - steps_run.go, index_copy.go: the run of those steps and the commits of
//     their output (RunAfterSteps), and the index as each step found it.
//   - owed.go, steps_record.go: what a run still has to do, written down before
//     it is done (Owed, StepsRecord), and what a stopped run left (SettleOwed,
//     StoppedBeforeMoves, StoppedAfterRebase).
//   - settle_handover.go: the handover of a --stack run whose rebase is done
//     (SettleHandover), and what a resume of it finishes first (TakeUp).
//   - owed_before.go: what an earlier run left owed, kept for undo of the run
//     that wrote over it (startOwedUndo, ForgetOwedOfRun).
//   - rewrite_due.go: RewriteDue, the checks and steps a fold, edit or steps
//     run may reach.
//   - adopt.go: wt sync resume --adopt, taking over a tip.
//   - recheck.go: Standing, what a verb re-reads once it holds the lock.
//   - tracked_status.go: trackedStatus, the one status read of the dirty
//     preconditions (the HEAD-on-branch check is repo.OnBranch).
//   - timings.go, tempdir.go: timing rows of checks and steps, and the
//     temporary directories a simulation or run opens.
//
// Used from outside: Preflight, Verdict, Request, Handover, Result, Rebase,
// Resume, StripStops, StopsLeft, VerifyFinished, VerifyLeft, StopPaths,
// AtHandoverStop, TodoHash, Recheck, RunAfterSteps, ChangedPaths,
// DeferredResult, StepsDue, RewriteDue, LookAtChecks, Folds, FoldStop, DueAtStop, Due, ProbeNeedsWith, Adopt, ProveAdoption,
// EachCommitMode, CheckStopOf, Unchecked, CheckFailure, LayerStep,
// StagedConflicts, RebaseInProgress, Timings, TimingSummary,
// RemoveTempDirs.
//
// # 4. Stack model
//
// Which branches are a stack, and how its layers move.
//
//   - stack.go: Parents, Members, Order, Descendants: the stack relation
//     across worktrees.
//   - stack_line.go: a stack held on one line: ReadLine, LineLayer, the layer
//     patterns, StackRequest and the drops and reconciliation it needs.
//   - stack_move.go: LayerHolder (what holds a layer), MoveLayers, and the
//     stack record a run keeps (StackRecord).
//   - descendants.go: side branches off the line, ReadSides and CarrySides.
//   - loose_layers.go: branches in no worktree that a run moves with the
//     line (ReadLoose, LooseLine).
//   - tree_guard.go: TreeGuard, the check that a fold changed nothing of the
//     line's content (its result is fold.guard in --json), with LostMergedLines
//     and GlobMatching.
//
// Used from outside: TreeGuard, GuardInput, GuardResult, LostMergedLines,
// GlobMatching, Parents, Members, Order, Descendants, ReadLine,
// LineLayer, CheckLayerPatterns, CheckLayers, StackRequest, LayerPlan,
// ReadHolder, LayerHolder, MoveLayers, LayerMove, StackRecord,
// WriteStackRecord, ReadStackRecord, ForgetStack, ReadSides, CarrySides,
// ReadLoose, LooseLine.
//
// # 5. Durable state and safety
//
// What a run leaves on disk so that it can be resumed, undone or refused.
//
//   - safety.go: the safety refs, result refs and pins (Safety, SafetyRef,
//     WriteResult, Pin, Disown).
//   - lock.go: the per-worktree lock (Acquire, AcquireAs, HeldFor,
//     LockBy, TakeOver, LockLive, ProcessRunning, HeldLocks).
//   - plan.go: the plan file and the State handed over at a stop
//     (WritePlanFile, WriteState, ReadState) and the one-line wordings of the
//     verbs' outcomes.
//   - format.go: the format each durable record carries, and the refusal of
//     one a newer wt or one from before v0.21.0 wrote (Format, NewerError,
//     OlderError).
//   - unread_records.go: the records on disk that no command takes, for the
//     doctors (UnreadRecords).
//   - owed.go: the deferred steps a run left owed.
//   - undo.go: Undo and UndoBranches, putting a line back.
//   - put_back.go: PutBackLine, an edit run's line put back at the tip the run
//     found when its layers were refused, and AbortRebase, a stack rebase
//     aborted when its plan could not be recorded.
//   - doctor.go: Doctor, the check of all of the above.
//   - gone.go: SplitGone and GoneWorktrees, the worktrees git still lists
//     although their folder is gone, and what a prune would take with them.
//   - way.go: Way and WayOut, the one sentence for where a verb left a
//     worktree.
//
// Used from outside: Safety, SafetyRef, WriteResult, Pin, Disown, Lock,
// Acquire, TakeOver, ReadLock, HeldLocks, ProcessRunning, GitDir, State,
// PlanPath, PlanHolders, RemovePlan, RenderPlan, WritePlanFile, WriteState,
// ReadState, Owed, OwedStep, ReadOwed, WriteOwed, MayCommitOwed, Undo,
// UndoBranches, Restored, Doctor, DoctorOptions, Check, SplitGone,
// GoneWorktrees, Way, HandoverWay, WayOut.
//
// # 6. Own remote
//
// A branch against its own remote.
//
//   - ownremote.go: Own, ReadOwn, OwnState; where a push goes (Push), the
//     fetch a run asks for (OwnAsk, with its refspec), and what blocks a
//     fast-forward or a push (OwnBlocks). The fast-forward itself is
//     syncrun's (own_remote.go).
//   - rename.go: RenameKeepingPush, a branch's rename that keeps its pushes
//     where they went.
//   - name_in_use.go: NameInUse, what refers to a branch by its name, so that
//     wt remove leaves the name alone.
//
// Used from outside: NameInUse, RenameKeepingPush, Own, ReadOwn, ReadOwnOrUnknown, OwnState, OwnRemote,
// OwnBlocks, Push, OwnAsk, Remotes.
package wtsync
