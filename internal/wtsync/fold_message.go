package wtsync

import (
	"regexp"
	"strings"
)

// squashTemplate matches the lines git writes, behind its comment prefix, into
// the message of a group it is folding: a commit of a finished fold carrying
// one was left with git's template instead of the message git makes of it.
func squashTemplate(dir string) (*regexp.Regexp, error) {
	// git takes the last of the two names the configuration holds; 1 is none.
	out, _, err := gitEnvAllow(dir, nil, nil, 1, "config", "--get-regexp", `^core\.comment(char|string)$`)
	if err != nil {
		return nil, err
	}
	prefix := "#"
	if out != "" {
		lines := strings.Split(out, "\n")
		_, prefix, _ = strings.Cut(lines[len(lines)-1], " ")
	}
	// auto picks a character per message.
	comment := regexp.QuoteMeta(prefix)
	if prefix == "auto" {
		comment = `\S`
	}
	return regexp.Compile(`(?m)^(?:` + comment + `) (This is a combination of \d+ commits\.|This is the 1st commit message:|This is the commit message #\d+:|The 1st commit message will be skipped:|The commit message #\d+ will be skipped:)$`)
}

// TemplateLeak is a commit of a rewritten line whose message is git's squash
// template.
type TemplateLeak struct {
	Commit, Subject string
}

// TemplateLeaks is the commits of onto..newTip whose message holds a line of
// git's squash template that no message of base..oldTip, the line before the
// rebase, held: a message a person wrote with such a line keeps it.
func TemplateLeaks(dir, base, oldTip, onto, newTip string) ([]TemplateLeak, error) {
	template, err := squashTemplate(dir)
	if err != nil {
		return nil, err
	}
	authored := map[string]bool{}
	old, err := messages(dir, base+".."+oldTip)
	if err != nil {
		return nil, err
	}
	for _, m := range old {
		for _, l := range template.FindAllString(m[1], -1) {
			authored[l] = true
		}
	}
	rewritten, err := messages(dir, onto+".."+newTip)
	if err != nil {
		return nil, err
	}
	var leaks []TemplateLeak
	for _, m := range rewritten {
		for _, l := range template.FindAllString(m[1], -1) {
			if !authored[l] {
				subject, _, _ := strings.Cut(m[1], "\n")
				leaks = append(leaks, TemplateLeak{Commit: m[0], Subject: subject})
				break
			}
		}
	}
	return leaks, nil
}

// messages is each commit of span, oldest first, as its id and message.
func messages(dir, span string) ([][2]string, error) {
	out, err := gitEnv(dir, nil, nil, "log", "--reverse", "--format=%H%x00%B%x00", span)
	if err != nil {
		return nil, err
	}
	var all [][2]string
	fields := strings.Split(out, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		all = append(all, [2]string{strings.TrimSpace(fields[i]), fields[i+1]})
	}
	return all, nil
}
