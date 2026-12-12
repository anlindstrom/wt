package wtsync

import "strings"

// lineCommit is a commit of a line with its message.
type lineCommit struct{ sha, subject, body string }

// readLineCommits is commits with their messages, in order.
func readLineCommits(dir string, commits []string) ([]lineCommit, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	out, err := gitEnv(dir, nil, nil, append([]string{"log", "-z", "--no-walk=unsorted", "--format=%H%x00%s%x00%b"}, commits...)...)
	if err != nil {
		return nil, err
	}
	var all []lineCommit
	for f := strings.Split(out, "\x00"); len(f) >= 3; f = f[3:] {
		all = append(all, lineCommit{sha: f[0], subject: f[1], body: f[2]})
	}
	return all, nil
}

// placesOf is where each commit of all is in it, by id.
func placesOf(all []lineCommit) map[string]int {
	places := make(map[string]int, len(all))
	for i, c := range all {
		places[c.sha] = i
	}
	return places
}
