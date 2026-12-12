package giturl

import "testing"

func TestHasCredentials(t *testing.T) {
	for _, url := range []string{
		"https://ghp_abc123@github.com/o/r.git",
		"https://user:pass@github.com/o/r.git",
		"HTTPS://token@host/r",
		"http://user@host:8080/r",
		"ftp://u@host/r",
		"ftps://u:p@host/r",
		"ssh://git:secret@host/r.git",
		"git+ssh://u:p@host/r",
		"file://u:p@localhost/tmp/r",
		"user:secret@host:path/r.git",
		"https://@host/r",
		"https://a@b@host/r",
		"https::https://token@host/r",
		"1x::https://tok@host/r",
	} {
		if !HasCredentials(url) {
			t.Errorf("%q has credentials", url)
		}
	}
	for _, url := range []string{
		"https://github.com/o/r.git",
		"https://host/path@not-userinfo",
		"https://host?q=a@b",
		"ssh://git@github.com/o/r.git",
		"git@github.com:o/r.git",
		"file:///tmp/a@b/r",
		"/tmp/repos/a@b",
		"./a:b@c",
		"../r",
		"ssh://[::1]/r",
		"",
	} {
		if HasCredentials(url) {
			t.Errorf("%q has no credentials", url)
		}
	}
}

func TestRedacted(t *testing.T) {
	for in, want := range map[string]string{ //nolint:gosec // G101: made-up credentials, to test their removal
		"https://ghp_abc@github.com/o/r.git": "https://github.com/o/r.git",
		"https://u:p@host:8443/r?x=1":        "https://host:8443/r?x=1",
		"https://a@b@host/r":                 "https://host/r",
		"ssh://git@host/r":                   "ssh://host/r",
		"git@github.com:o/r.git":             "github.com:o/r.git",
		"user:secret@host:r":                 "host:r",
		"https::https://tok@host/r":          "https::https://host/r",
		"https://host/path@x":                "https://host/path@x",
		"/tmp/a@b":                           "/tmp/a@b",
		"a@b":                                "b",
		"/tmp/a://u@host/o/r":                "/tmp/a://u@host/o/r",
		"https://host?q=@other/o/r":          "https://host?q=@other/o/r",
		"ssh://git@[::1]:22/o/r":             "ssh://[::1]:22/o/r",
		"user:pw@[::1]:repo":                 "[::1]:repo",
		"user:pw@[fe80::1]:o/r":              "[fe80::1]:o/r",
		"1x::https://tok@host/r":             "1x::https://host/r",
	} {
		if got := Redacted(in); got != want {
			t.Errorf("redacted(%q) = %q, want %q", in, got, want)
		}
	}
	for _, url := range []string{"https://t@h/r", "ssh://u:p@h/r", "u:p@h:r", "user:pw@[::1]:repo"} {
		if HasCredentials(Redacted(url)) {
			t.Errorf("redacted(%q) still has credentials", url)
		}
	}
}

func TestSameRepository(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"https://github.com/o/r.git", "git@github.com:o/r.git", true},
		{"https://github.com/o/r", "ssh://git@GitHub.com/o/r.git", true},
		{"https://github.com/o/r", "ssh://git@github.com:22/o/r/", true},
		{"https://github.com/o/r", "https://github.com/o/other", false},
		{"https://github.com/o/r", "https://gitlab.com/o/r", false},
		{"/srv/git/r.git", "/srv/git/r.git", true},
		{"/srv/git/r.git", "/srv/git/r", false},
		{"/srv/git/r.git", "git@host:srv/git/r.git", false},
		{"https://a@b@host/o/r", "https://host/o/r", true},
		{"ssh://git@[::1]:22/o/r", "https://[::1]/o/r", true},
		{"https::https://tok@host/o/r", "https://host/o/r", true},
		{"://host/o/r", "https://host/o/r", false},
		{"file:////host/o/r", "https://host/o/r", false},
		// Known misreadings of malformed URLs, unchanged from before.
		{"/tmp/a://u@host/o/r", "https://host/o/r", true},
		{"https://host?q=@other/o/r", "https://other/o/r", true},
		{"user:pw@host:o/r", "https://host/o/r", false},
	} {
		if got := SameRepository(c.a, c.b); got != c.want {
			t.Errorf("SameRepository(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestHostAndPath(t *testing.T) {
	for _, c := range []struct {
		url, host, path string // both "" when it lacks one
	}{
		{"https://GitHub.com/o/r.git", "github.com", "o/r.git"},
		{"ssh://git@host:22/o/r", "host", "o/r"},
		{"git@host:o/r", "host", "o/r"},
		{"git@host:/o/r", "host", "o/r"},
		{"https://me@example.com@host/o/r", "host", "o/r"},
		{"ssh://git@[::1]:22/o/r", "[::1]", "o/r"},
		{"https://host/", "", ""},
		{"https://host", "", ""},
		{"file:///srv/o/r", "", ""},
		{"file:////host/o/r", "", ""},
		{"://host/o/r", "", ""},
		{"/srv/o/r", "", ""},
		// Known misreadings of malformed URLs, unchanged from before.
		{"/tmp/a://u@host/o/r", "host", "o/r"},
		{"https://host?q=@other/o/r", "other", "o/r"},
		{"user:pw@host:o/r", "user", "pw@host:o/r"},
	} {
		host, path, ok := HostAndPath(c.url)
		if host != c.host || path != c.path || ok != (c.host != "") {
			t.Errorf("HostAndPath(%q) = %q, %q, %v, want %q, %q", c.url, host, path, ok, c.host, c.path)
		}
	}
}

func TestIsLocalPath(t *testing.T) {
	for url, want := range map[string]bool{
		"/srv/git/r.git":    true,
		"../r":              true,
		"backup":            true,
		"a@b":               true,
		"/tmp/a:b":          true,
		"./a:b":             true,
		"host:o/r":          false,
		"git@host:o/r":      false,
		"https://host/o/r":  false,
		"file:///srv/o/r":   false,
		"/tmp/a://host/o/r": false,
	} {
		if got := IsLocalPath(url); got != want {
			t.Errorf("IsLocalPath(%q) = %v, want %v", url, got, want)
		}
	}
}
