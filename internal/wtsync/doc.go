// Package wtsync keeps worktrees rebased on trunk: it reads a repository's
// declaration of its conflict shapes, resolves those shapes deterministically,
// and simulates a rebase before anything is touched (an autosquash fold's
// stops are the exception: a run says it does not simulate them).
//
// The package is flat; its files fall into six parts. Start in the file named
// for each.
//
// # 1. Declaration and strategies
//
// What .wt-sync.yaml says and how each named strategy resolves a conflict:
// config.go for the declaration, strategy.go for the table of strategies.
//
// # 2. Simulation and assessment
//
// What a rebase would do, worked out in the object store with nothing of the
// user's touched, and the class a worktree falls in: triage.go, and replay.go
// for the replay itself. move.go and order.go plan the move! and order!
// commits of a line the same way.
//
// # 3. Rebase driver
//
// The run itself. One unexported driver value carries a run from rebase.go;
// its methods sit in several files, one phase each. sequencer.go reads what
// git's own files say of a rebase in progress, owed.go and steps_record.go
// write down what a run still has to do before it does it.
//
// # 4. Stack model
//
// Which branches are a stack, and how its layers move: stack.go across
// worktrees, stack_line.go for a stack held on one line, stack_move.go for the
// layers a run moves.
//
// # 5. Durable state and safety
//
// What a run leaves on disk so that it can be resumed, undone or refused:
// safety.go for the refs, lock.go, plan.go for the handover at a stop,
// push_record.go, undo.go, and format.go for the format most records carry.
//
// # 6. Own remote
//
// A branch against its own remote: ownremote.go, and branch_push.go for where
// each branch of a stack goes.
package wtsync
