package wtsync

import "strings"

// StackPushCommand is wt sync push <work> --stack with flags, as printed for
// pasting into a shell. A work name that reads as a flag goes last, after --.
func StackPushCommand(work string, flags ...string) string {
	return stackCommand("push", work, flags...)
}

// StackStepsCommand is wt sync steps <work> --stack, as StackPushCommand
// prints a command.
func StackStepsCommand(work string) string { return stackCommand("steps", work) }

func stackCommand(verb, work string, flags ...string) string {
	args := append([]string{"--stack"}, flags...)
	if strings.HasPrefix(work, "-") {
		args = append(args, "--", ShellArg(work))
	} else {
		args = append([]string{ShellArg(work)}, args...)
	}
	return "wt sync " + verb + " " + strings.Join(args, " ")
}

// UndoCommand is wt sync undo <work>, as StackPushCommand prints a command.
func UndoCommand(work string) string { return workCommand("undo", work) }

// StepsCommand is wt sync steps <work>, as StackPushCommand prints a command.
func StepsCommand(work string) string { return workCommand("steps", work) }

// everyStepCommand is wt sync steps <work> --all, as StackPushCommand prints a
// command.
func everyStepCommand(work string) string {
	if work == "" || strings.HasPrefix(work, "-") {
		return workCommand("steps --all", work)
	}
	return workCommand("steps", work) + " --all"
}

// workCommand is wt sync <verb> <work>, bare without a work.
func workCommand(verb, work string) string {
	if work == "" {
		return "wt sync " + verb
	}
	if strings.HasPrefix(work, "-") {
		return "wt sync " + verb + " -- " + ShellArg(work)
	}
	return "wt sync " + verb + " " + ShellArg(work)
}

// ShellArg is s as a printed command takes it: quoted where a shell would
// read it as anything but itself.
func ShellArg(s string) string {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./@+=:,-", r)
	}
	// zsh expands a word that starts with = to a command's path.
	if s != "" && !strings.HasPrefix(s, "=") && strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0 {
		return s
	}
	return shellQuote(s)
}
